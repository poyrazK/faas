package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// EdgeRuleWAFResolved is the compiled kind=waf matcher payload (ADR-831
// step 1). Scoring values are the effective ones stored by apid.
type EdgeRuleWAFResolved struct {
	EdgeRuleCondition
	ID               string
	AccountID        string
	AppID            string
	Priority         int
	PathGlob         string
	Methods          map[string]bool
	MatchHeaders     map[string]string
	ParanoiaLevel    int
	AnomalyThreshold int
	ExcludeRuleIDs   []int
	InspectBodyBytes int
	// ExcludeFields are the rule's exclude_fields (ADR-831 amendment 30).
	ExcludeFields []api.EdgeWAFFieldExclusion
	// GraphQLPaths are the rule's graphql_paths (ADR-831 amendment 26).
	GraphQLPaths []string
	// Mode is observe, warn or block (api.EdgeWAFMode*).
	Mode string
}

// PickFirstWAFMatch returns the first priority-ordered WAF rule matching the
// request path, method, and optional header conditions. Paths match
// protectively, like the other gates that can deny a request: a block rule
// on /admin/* also covers /ADMIN/x and /public/../admin/x.
func PickFirstWAFMatch(rules []EdgeRuleWAFResolved, requestPath, method string, requestHeaders ...http.Header) *EdgeRuleWAFResolved {
	for i := range rules {
		rule := &rules[i]
		if len(requestHeaders) > 0 && !RequestHeaderConditionsMatch(rule.MatchHeaders, requestHeaders[0]) {
			continue
		}
		if !protectiveMethodMatch(rule.Methods, method) {
			continue
		}
		if rule.PathGlob != "" {
			if ok, _ := protectivePathMatch(rule.PathGlob, requestPath); !ok {
				continue
			}
		}
		return rule
	}
	return nil
}

// WAFEdgeRuleMatcher is optional so existing matchers do not have to grow
// when the WAF kind is not wired.
type WAFEdgeRuleMatcher interface {
	MatchWAF(ctx context.Context, host, path, method string) *EdgeRuleWAFResolved
}

// WAFSample is one request handed to the inspector after the gateway has
// finished with it. Header is a clone and Body is at most the rule's
// InspectBodyBytes; neither aliases live request state.
type WAFSample struct {
	AppID     string
	AccountID string
	// Plan sets the app's check budgets (ADR-831 amendment 31).
	Plan             api.Plan
	RuleID           string
	RequestID        string
	ParanoiaLevel    int
	AnomalyThreshold int
	ExcludeRuleIDs   []int
	// ExcludeFields are the rule's field exclusions that cover this
	// request's path (ADR-831 amendment 30).
	ExcludeFields []api.EdgeWAFFieldExclusion
	ClientIP      string
	Method        string
	Host          string
	URI           string
	Proto         string
	Header        http.Header
	Body          []byte
	BodyTruncated bool
	// bodyLimit is how much decoded body the off-path check scores
	// (DecodeBody); 0 applies api.EdgeWAFDefaultInspectBodyBytes.
	bodyLimit int
	// SentBody is the body as sent when Body is a decoding of it that
	// differs (inflated, or converted from the declared charset;
	// ADR-20261202210153 amendment 9), else nil. Not every app decodes what
	// the headers declare, so in-path checks score both.
	SentBody          []byte
	SentBodyTruncated bool
	// Strict applies ADR-831 amendment 21 (platform flag
	// edge_waf_strict_inspection): the wider in-path rule set, and a URI
	// past the inspection bound reported as uninspected. Without it an
	// in-path check scores the earlier rule set on the URI's first 8 KiB.
	Strict bool
	// GraphQL marks a request to a GraphQL endpoint under the platform flag
	// edge_waf_graphql_values: checks score its values, not its query text
	// (ADR-831 amendment 26).
	GraphQL bool
	// country resolves the client's country on demand for a detection
	// event (ResolveCountry); nil when the request had no match context.
	country func() string
	// penalize counts an off-path detection toward the rule's penalty box
	// (PenalizeDetection, ADR-831 amendment 24); nil when it would not.
	penalize func(cookiesOnly, oversized bool)
}

// WAFInspector evaluates samples off the request path. Submit must never
// block; an inspector that cannot take the sample drops and counts it.
type WAFInspector interface {
	Submit(WAFSample)
}

// WAF in-path check outcomes (ADR-831 amendment 4).
const (
	WAFInlineClean    = "clean"
	WAFInlineDetected = "detected"
	WAFInlineSkipped  = "skipped"
	WAFInlineError    = "error"
)

// WAFInlineResult is the verdict of an in-path header/URI check.
type WAFInlineResult struct {
	Outcome    string
	RuleIDs    []int
	Categories []string
	Score      int
	// Locations name where the scoring rules matched (ADR-831 amendment
	// 27).
	Locations []string
	Seconds   float64
	// SkipReason says why a WAFInlineSkipped check did not run.
	SkipReason string
	// CookiesOnly marks a detection whose every scoring match was in a
	// request cookie. It still blocks, but never boxes the client: a page on
	// another host of a shared apps domain can plant such a cookie in a
	// visitor's browser (ADR-831 amendment 18).
	CookiesOnly bool
	// Oversized marks a detection for headers or a URI past what a check
	// scores (api.EdgeWAFHeadersExceedInspection, ADR-831 amendment 20;
	// api.EdgeWAFURIExceedsInspection, amendment 21). It blocks but never
	// boxes the client: large cookies, tokens and queries are not attacks.
	Oversized bool
}

// Why an in-path check was skipped (gateway_waf_inline_skips_total, ADR-831
// amendment 12).
const (
	// WAFInlineSkipBudget: the app had used its inline budget.
	WAFInlineSkipBudget = "budget"
	// WAFInlineSkipBusy: every check slot on the node stayed busy through
	// the slot wait.
	WAFInlineSkipBusy = "busy"
	// WAFInlineSkipAccountShare: every check slot stayed busy through the
	// slot wait while the app's account held at least its share of them
	// (api.EdgeWAFInlineAccountSharePercent), so other accounts were served
	// first. One account's own load, not a node capacity shortfall.
	WAFInlineSkipAccountShare = "account_share"
	// WAFInlineSkipNetworkBudget: the client's network (/24, IPv6 /48) had
	// used its share of the app's WAF emergency budget (ADR-20261202210153
	// amendment 4). Emergency checks only.
	WAFInlineSkipNetworkBudget = "network_budget"
)

// WAFInlineChecker scores a sample's headers and URI on the request
// goroutine for warn and block rules. It must return promptly: a check it
// cannot afford is reported as WAFInlineSkipped and the request passes.
type WAFInlineChecker interface {
	CheckInline(WAFSample) WAFInlineResult
}

// inlineDecodeAdmit is the kind=waf check's decode budget for app, nil
// when the checker keeps none.
func (h *Handler) inlineDecodeAdmit(app App) wafDecodeAdmit {
	b, ok := h.wafInline.(WAFInlineDecodeBudget)
	if !ok {
		return nil
	}
	return func() (bool, func(time.Duration)) { return b.AdmitInlineDecode(app.ID, app.Plan) }
}

// WithWAFInspector arms off-path kind=waf inspection (every mode).
func (h *Handler) WithWAFInspector(inspector WAFInspector) *Handler {
	h.wafInspector = inspector
	return h
}

// WithWAFInlineChecker arms in-path header/URI checks for warn and block
// rules. Without it those rules behave like observe.
func (h *Handler) WithWAFInlineChecker(checker WAFInlineChecker) *Handler {
	h.wafInline = checker
	return h
}

// applyEdgeRuleWAF is the kind=waf gate (ADR-831). Warn and block rules first
// check headers, URI and, under edge_waf_strict_inspection and
// edge_waf_inline_body, the first api.EdgeWAFMaxInlineBodyBytes of the body
// in-path (amendment 22): a
// detection under block is answered with 403 here (handled=true); under warn
// the response is tagged and the request passes. Otherwise, and for observe
// rules, the body prefix is recorded as later stages read it, and the
// returned func submits the sample off-path once the request is finished
// (ServeHTTP defers it). Body bytes past the in-path bound are reported, not
// blocked. For an account the edge_waf_blocking platform flag leaves out,
// warn and block rules are inspected as observe (ADR-20261023113721).
func (h *Handler) applyEdgeRuleWAF(w http.ResponseWriter, r *http.Request, app App, rec *statusRecorder) (handled bool, submit func()) {
	return h.applyEdgeRuleWAFBody(w, r, app, rec, &wafInlineBody{})
}

// applyEdgeRuleWAFBody is applyEdgeRuleWAF with the request's in-path body
// read, which the emergency check (ADR-20261202210153) may already have done.
func (h *Handler) applyEdgeRuleWAFBody(w http.ResponseWriter, r *http.Request, app App, rec *statusRecorder, body *wafInlineBody) (handled bool, submit func()) {
	var submits []func()
	for _, rule := range h.matchEdgeRuleWAF(r, app) {
		handled, submit := h.applyEdgeRuleWAFRule(w, r, app, rec, rule, body)
		if handled {
			return true, nil
		}
		if submit != nil {
			submits = append(submits, submit)
		}
	}
	switch len(submits) {
	case 0:
		return false, nil
	case 1:
		return false, submits[0]
	}
	return false, func() {
		for _, submit := range submits {
			submit()
		}
	}
}

// applyEdgeRuleWAFRule applies one matched waf rule.
func (h *Handler) applyEdgeRuleWAFRule(w http.ResponseWriter, r *http.Request, app App, rec *statusRecorder, rule *EdgeRuleWAFResolved, body *wafInlineBody) (handled bool, submit func()) {
	sample := newWAFSample(r, app, rule)
	sample.Strict = h.edgeFeatureReleased(platformflags.EdgeWAFStrictInspection, app)
	sample.GraphQL = wafGraphQLRequest(r, rule) && h.edgeFeatureReleased(platformflags.EdgeWAFGraphQLValues, app)
	if (rule.Mode == api.EdgeWAFModeWarn || rule.Mode == api.EdgeWAFModeBlock) && h.edgeFeatureReleased(platformflags.EdgeWAFBlocking, app) {
		if sample.Strict && h.wafInline != nil && h.edgeFeatureReleased(platformflags.EdgeWAFInlineBody, app) {
			body.inspect(w, r, app, api.EdgeWAFMaxInlineBodyBytes, h.inlineDecodeAdmit(app)).apply(&sample)
		}
		res := h.checkEdgeRuleWAFInline(rule, sample)
		outcome := res.Outcome
		if outcome == WAFInlineDetected {
			if rule.Mode == api.EdgeWAFModeBlock {
				api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeWAFBlocked, "Request blocked",
					"blocked by edge rule "+rule.ID+" (kind=waf)"))
				if !res.CookiesOnly && !res.Oversized {
					h.penalizeEdgeRuleRejection(r, app, rule.ID)
				}
				return true, nil
			}
			// The header names the edge rule, not the CRS rule, so the
			// response does not teach a caller which signature fired.
			rec.installHeaderOps([]EdgeRuleHeaderOp{{Action: "set", Name: "X-WAF-Warning", Value: rule.ID}})
			if !requestHasBody(r) {
				return false, nil
			}
			// The request still reaches the app: sample its body, so the
			// rule's whole inspect_body_bytes is scored with every rule
			// family and reported, past the in-path prefix (amendment 22) or
			// past an oversized URI or headers that scored nothing
			// (amendment 21). Without a body there is nothing more to find.
			return false, h.sampleEdgeRuleWAF(r, rule, sample)
		}
		// The in-path check has scored the headers, URI and body prefix.
		// Without a body, an off-path sample would only add the rule
		// families the in-path set leaves out, for a full-rule-set
		// evaluation competing with in-path checks for the same CPUs
		// (ADR-831 amendment 6). A body is still sampled: the sampled check
		// scores the rule's whole inspect_body_bytes with every rule family.
		// A skipped or failed check is still sampled.
		if outcome == WAFInlineClean && !requestHasBody(r) {
			return false, nil
		}
		// A block rule let this request through, so an attack the sampled
		// check finds was past the in-path bounds or unchecked: it counts
		// toward the rule's penalty (amendment 24).
		if rule.Mode == api.EdgeWAFModeBlock {
			sample.penalize = h.sampledWAFPenalty(r, app, rule.ID)
		}
	}
	return false, h.sampleEdgeRuleWAF(r, rule, sample)
}

// wafGraphQLRequest reports whether r reaches a GraphQL endpoint (ADR-831
// amendment 26): a path in api.EdgeWAFGraphQLDefaultPaths or the rule's
// graphql_paths. The path decides, never the Content-Type: a client picks
// its own, and application/graphql on a REST route would stop the check
// scoring that route's names and comments.
func wafGraphQLRequest(r *http.Request, rule *EdgeRuleWAFResolved) bool {
	return api.EdgeWAFGraphQLPath(r.URL.Path, rule.GraphQLPaths)
}

func requestHasBody(r *http.Request) bool {
	return r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0
}

// wafInlineBody is the body prefix the in-path checks score: the first
// api.EdgeWAFMaxInlineBodyBytes for warn and block rules (ADR-831 amendment
// 22), up to api.EdgeWAFEmergencyMaxBodyBytes for emergency rules
// (ADR-20261202210153 amendment 7). It reads each byte at most once per
// request however many checks ask, reading further only when a check asks
// for more than was read.
type wafInlineBody struct {
	started bool
	// skip is set when the body is not to be read in-path at all.
	skip bool
	buf  []byte
	// eof is set once buf holds the whole body.
	eof bool
	// rest is the body after buf; total is the admission-like deadline.
	rest  io.ReadCloser
	total time.Time
	// err is what ended an in-path read early.
	err error
	// The decoding of buf, made once per request at the largest limit
	// inspected (decodedLimit; 0 before the first).
	decoded      wafBodyView
	decodedLimit int
}

// wafBodyView is a body as the in-path checks score it.
type wafBodyView struct {
	Body          []byte
	Truncated     bool
	Sent          []byte // the bytes as sent when Body differs from them, else nil
	SentTruncated bool
}

func (v wafBodyView) apply(s *WAFSample) {
	s.Body, s.BodyTruncated = v.Body, v.Truncated
	s.SentBody, s.SentBodyTruncated = v.Sent, v.SentTruncated
}

// read returns the first limit bytes of r's body, and whether the body is
// longer, and puts the bytes it read back in front of the rest, so the app
// and the off-path sample receive the body unchanged.
//
// It reads under upload admission's deadlines (admitRequestBody): the
// size-derived total and the sliding idle read deadline, so a client that
// stalls is held no longer than admission would hold it. Native gRPC, which
// expects a reply before its body ends, is never read. An upgrade request is
// read when it declares a body, though admission leaves it alone: a real
// handshake has none, any client can add Connection: Upgrade, and servers
// that do not speak the named protocol run the request as usual (ADR-831
// amendment 28).
// Every Content-Encoding is read: one the WAF cannot undo is scored as sent
// (ADR-20261202210153 amendment 9). It returns nothing when the connection
// cannot take a read deadline, and
// for a body whose read failed: the error is put back after the bytes read,
// for admission to answer.
func (b *wafInlineBody) read(w http.ResponseWriter, r *http.Request, app App, limit int) ([]byte, bool) {
	if !b.started {
		b.started = true
		if !requestHasBody(r) || nativeGRPCBody(r, app) {
			b.skip = true
		}
		b.rest = r.Body
		b.total = time.Now().Add(api.RequestUploadTimeoutForBytes(max(r.ContentLength, 0)))
	}
	if b.skip {
		return nil, false
	}
	// With a known length read exactly what is needed; without one read a
	// byte past limit to learn whether the body is longer.
	want := limit + 1
	if r.ContentLength >= 0 {
		want = int(min(r.ContentLength, int64(limit)))
	}
	if !b.eof && len(b.buf) < want && !b.fill(w, r, want) {
		return nil, false
	}
	n := min(len(b.buf), limit)
	if r.ContentLength >= 0 {
		return b.buf[:n], r.ContentLength > int64(limit)
	}
	return b.buf[:n], len(b.buf) > limit
}

// wafDecodeAdmit asks a check's budget whether the body may be decoded for
// it, and returns how to charge the decode's measured time; nil admits
// without charging (ADR-20261202210153 amendment 10).
type wafDecodeAdmit func() (ok bool, charge func(took time.Duration))

// WAFInlineDecodeBudget is optionally implemented by a WAFInlineChecker: the
// gateway decodes a body for a kind=waf check only while the app's check
// budget allows, and charges the decode to it.
type WAFInlineDecodeBudget interface {
	AdmitInlineDecode(appID string, plan api.Plan) (ok bool, charge func(took time.Duration))
}

// WAFEmergencyDecodeBudget is WAFInlineDecodeBudget for the emergency check,
// whose budget is the app's and the client network's.
type WAFEmergencyDecodeBudget interface {
	AdmitEmergencyDecode(appID, clientIP string) (ok bool, charge func(took time.Duration))
}

// inspect is read, decoded into what the app's framework parses: inflated,
// in UTF-8 and without a byte order mark (decodeWAFBody). The app still
// receives the body as sent.
//
// The body is decoded once per request, at the largest limit asked for; a
// smaller limit gets a prefix of that decoding. The decode is charged to
// the budget of the check that asked for it; a check whose budget is spent
// scores the body as sent, undecoded.
func (b *wafInlineBody) inspect(w http.ResponseWriter, r *http.Request, app App, limit int, admit wafDecodeAdmit) wafBodyView {
	raw, truncated := b.read(w, r, app, limit)
	if raw == nil {
		return wafBodyView{Truncated: truncated}
	}
	if b.decodedLimit < limit {
		b.decodedLimit = limit
		var charge func(time.Duration)
		ok := true
		if admit != nil {
			ok, charge = admit()
		}
		if ok {
			start := time.Now()
			b.decoded = decodeWAFBody(wafBrotliDecodes, raw, truncated, r.Header.Get("Content-Encoding"), r.Header.Get("Content-Type"), limit)
			if charge != nil {
				charge(time.Since(start))
			}
		} else {
			b.decoded = wafBodyView{Body: raw, Truncated: truncated}
		}
	}
	v := b.decoded
	if len(v.Body) > limit {
		v.Body, v.Truncated = v.Body[:limit], true
	}
	if len(v.Sent) > limit {
		v.Sent, v.SentTruncated = v.Sent[:limit], true
	}
	return v
}

// fill reads the body until buf holds want bytes or the body ends, and puts
// buf back in front of the rest. It reports false, and stops reading this
// request's body in-path, when the connection cannot take a read deadline
// or the read failed.
func (b *wafInlineBody) fill(w http.ResponseWriter, r *http.Request, want int) bool {
	controller := http.NewResponseController(w)
	if err := controller.SetReadDeadline(wafBodyReadDeadline(b.total)); err != nil {
		b.skip = true
		return false
	}
	defer func() { _ = controller.SetReadDeadline(time.Time{}) }()
	buf := slices.Grow(b.buf, want-len(b.buf))[:want]
	n := len(b.buf)
	var err error
	for n < len(buf) && err == nil {
		var m int
		m, err = b.rest.Read(buf[n:])
		n += m
		if err == nil {
			_ = controller.SetReadDeadline(wafBodyReadDeadline(b.total))
		}
	}
	b.buf = buf[:n]
	if err != nil && !errors.Is(err, io.EOF) {
		r.Body = &wafReplayedBody{Reader: io.MultiReader(bytes.NewReader(b.buf), wafErrReader{err}), Closer: b.rest}
		b.skip, b.err = true, err
		return false
	}
	b.eof = errors.Is(err, io.EOF) || (r.ContentLength >= 0 && int64(n) >= r.ContentLength)
	r.Body = &wafReplayedBody{Reader: io.MultiReader(bytes.NewReader(b.buf), b.rest), Closer: b.rest}
	return true
}

// refuseUpgradeReadError answers an upgrade request whose body failed to
// read in-path, reporting whether it did. Upload admission answers the error
// put back for any other request, but passes upgrades on, so the bytes that
// did arrive would reach the app unscored (ADR-831 amendment 28).
func (b *wafInlineBody) refuseUpgradeReadError(w http.ResponseWriter, r *http.Request) bool {
	if b.err == nil || !isUpgradeRequest(r) {
		return false
	}
	_ = b.rest.Close()
	writeRequestBodyReadError(w, r, b.err, !time.Now().Before(b.total), api.RequestUploadTimeoutForBytes(max(r.ContentLength, 0)))
	return true
}

// wafBodyReadDeadline is the next read's deadline: the idle timeout from
// now, or the total deadline if that comes first, as admission sets them.
func wafBodyReadDeadline(total time.Time) time.Time {
	if idle := time.Now().Add(api.RequestUploadIdleTimeout); idle.Before(total) {
		return idle
	}
	return total
}

// wafReplayedBody is a request body with the bytes already read put back in
// front of the rest.
type wafReplayedBody struct {
	io.Reader
	io.Closer
}

// wafErrReader returns the error the in-path read hit, after the bytes read
// before it, so admission reports it as it would have.
type wafErrReader struct{ err error }

func (e wafErrReader) Read([]byte) (int, error) { return 0, e.err }

func (h *Handler) matchEdgeRuleWAF(r *http.Request, app App) []*EdgeRuleWAFResolved {
	if h.edgeRules == nil || (h.wafInspector == nil && h.wafInline == nil) {
		return nil
	}
	matcher, ok := h.edgeRules.(WAFEdgeRuleMatcher)
	if !ok {
		return nil
	}
	rules := matchEdgeGates(r, func(ctx context.Context, path string) *EdgeRuleWAFResolved {
		return matcher.MatchWAF(ctx, hostname(r.Host), path, r.Method)
	})
	if len(rules) == 0 {
		h.metrics.ObserveEdgeRuleMatch("waf", "miss")
		return nil
	}
	out := rules[:0]
	for _, rule := range rules {
		if rule.AccountID != app.AccountID {
			h.metrics.ObserveEdgeRuleMatch("waf", "blocked")
			continue
		}
		h.metrics.ObserveEdgeRuleMatch("waf", "match")
		out = append(out, rule)
	}
	return out
}

func newWAFSample(r *http.Request, app App, rule *EdgeRuleWAFResolved) WAFSample {
	uri := originalRequestURI(r)
	sample := WAFSample{
		AppID: app.ID, AccountID: app.AccountID, Plan: app.Plan, RuleID: rule.ID,
		RequestID: requestIDFrom(r),
		// A rule kept from a higher plan runs at the level this one has.
		ParanoiaLevel:    min(rule.ParanoiaLevel, api.EdgeWAFLimitsFor(app.Plan).MaxParanoiaLevel),
		AnomalyThreshold: rule.AnomalyThreshold,
		ExcludeRuleIDs:   rule.ExcludeRuleIDs,
		ExcludeFields:    api.EdgeWAFFieldExclusionsFor(rule.ExcludeFields, uri),
		Method:           r.Method,
		Host:             r.Host,
		URI:              uri,
		Proto:            r.Proto,
		Header:           r.Header.Clone(),
		country:          wafSampleCountry(r.Context()),
	}
	if ip, ok := clientIPFromTrustedXFF(r); ok {
		sample.ClientIP = ip.String()
	}
	return sample
}

// checkEdgeRuleWAFInline runs the in-path check and returns its result, with
// an empty Outcome when no checker is wired. Only WAFInlineDetected acts on
// the request: a skipped or failed check fails open.
func (h *Handler) checkEdgeRuleWAFInline(rule *EdgeRuleWAFResolved, sample WAFSample) WAFInlineResult {
	if h.wafInline == nil {
		return WAFInlineResult{}
	}
	var res WAFInlineResult
	switch {
	case sample.Strict && api.EdgeWAFURIExceedsInspection(sample.URI):
		// Scoring the whole URI let a few long ones a second empty the
		// app's check budget; scoring part of it would let a client hide
		// a payload past the cut (ADR-831 amendment 21).
		res = WAFInlineResult{Outcome: WAFInlineDetected, Categories: []string{api.EdgeWAFCategoryUninspectedURI}, Oversized: true}
	case api.EdgeWAFHeadersExceedInspection(sample.Header):
		// A check would leave part of the headers unscored, which a
		// client can use to hide a payload (ADR-831 amendment 20).
		res = WAFInlineResult{Outcome: WAFInlineDetected, Categories: []string{api.EdgeWAFCategoryUninspectedHeaders}, Oversized: true}
	default:
		res = h.wafInline.CheckInline(sample)
		// The app may parse the body as sent rather than as decoded
		// (ADR-20261202210153 amendment 9): score that too.
		if res.Outcome == WAFInlineClean && sample.SentBody != nil {
			sent := sample
			sent.Body, sent.BodyTruncated, sent.SentBody = sample.SentBody, sample.SentBodyTruncated, nil
			alt := h.wafInline.CheckInline(sent)
			seconds := res.Seconds + alt.Seconds
			// A skipped second check leaves the request's body partly
			// unchecked, so it is sampled like any skipped check.
			if alt.Outcome != WAFInlineClean {
				res = alt
			}
			res.Seconds = seconds
		}
	}
	outcome := res.Outcome
	if outcome == WAFInlineDetected {
		outcome = "warned"
		if rule.Mode == api.EdgeWAFModeBlock {
			outcome = "blocked"
		}
		for _, c := range res.Categories {
			h.metrics.ObserveWAFDetection(sample.AppID, c)
		}
		for _, id := range res.RuleIDs {
			h.metrics.ObserveWAFRuleMatch(sample.AppID, id)
		}
		event := EdgeRuleEventWarned
		if rule.Mode == api.EdgeWAFModeBlock {
			event = EdgeRuleEventBlocked
		}
		h.recordWAFEvent(sample, event, res)
	}
	h.metrics.ObserveWAFInline(sample.AppID, outcome, res.Seconds)
	if res.Outcome == WAFInlineSkipped {
		h.metrics.ObserveWAFInlineSkip(sample.AppID, res.SkipReason)
	}
	return res
}

// sampleEdgeRuleWAF wraps r.Body to record the inspected prefix and returns
// the func that submits the sample off-path.
func (h *Handler) sampleEdgeRuleWAF(r *http.Request, rule *EdgeRuleWAFResolved, sample WAFSample) func() {
	if h.wafInspector == nil {
		return nil
	}
	var recorder *wafBodyRecorder
	if requestHasBody(r) {
		limit := rule.InspectBodyBytes
		if limit < 1 || limit > api.MaxEdgeWAFInspectBodyBytes {
			limit = api.EdgeWAFDefaultInspectBodyBytes
		}
		sample.bodyLimit = limit
		recorder = &wafBodyRecorder{ReadCloser: r.Body, limit: limit}
		r.Body = recorder
	}
	inspector := h.wafInspector
	return func() {
		if recorder != nil {
			// As sent: the inspector decodes it on its own time (DecodeBody).
			sample.Body, sample.BodyTruncated = recorder.snapshot()
			sample.SentBody, sample.SentBodyTruncated = nil, false
		}
		inspector.Submit(sample)
	}
}

// wafBodyRecorder copies the first `limit` bytes that pass through Read. The
// proxy transport may read the body on its own goroutine, so the prefix is
// guarded by a mutex and copied out by snapshot.
type wafBodyRecorder struct {
	io.ReadCloser
	mu        sync.Mutex
	limit     int
	prefix    []byte
	truncated bool
}

func (b *wafBodyRecorder) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.mu.Lock()
		room := b.limit - len(b.prefix)
		switch {
		case room >= n:
			b.prefix = append(b.prefix, p[:n]...)
		case room > 0:
			b.prefix = append(b.prefix, p[:room]...)
			b.truncated = true
		default:
			b.truncated = true
		}
		b.mu.Unlock()
	}
	return n, err
}

func (b *wafBodyRecorder) snapshot() ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.prefix...), b.truncated
}
