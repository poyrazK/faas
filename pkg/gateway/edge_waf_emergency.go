package gateway

// WAF emergency rules (ADR-20261202210153): operator rules for a new exploit,
// checked in-path for every app before its own edge rules. An observe rule
// records its matches; a block rule answers 403 naming the rule. A check the
// node cannot afford is skipped and the request passes, as for kind=waf.

import (
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// WAFEmergencyMatch is one emergency rule a request matched.
type WAFEmergencyMatch struct {
	// ID is the rule's GM-NNNN id; RuleUUID is the rule_id its events are
	// recorded under.
	ID, Title, Reference, Mode, RuleUUID string
	SecLangID                            int
	// Locations name where it matched (ADR-831 amendment 27).
	Locations []string
}

// WAFEmergencyResult is an in-path emergency check's outcome: one of the
// WAFInline* outcomes, with WAFInlineDetected meaning at least one match.
type WAFEmergencyResult struct {
	Outcome    string
	Matches    []WAFEmergencyMatch
	Seconds    float64
	SkipReason string
	// Refuse: the check was skipped because the client's network is over
	// its share of the app's budget while a block rule applies to the app,
	// so the request gets 429 rather than passing unchecked
	// (ADR-20261202210153 amendment 4).
	Refuse bool
	// Spare: the app had spent its own emergency budget and the check ran
	// on the gateway's spare budget (amendment 8).
	Spare bool
}

// WAFEmergencyChecker checks requests against the active emergency rules.
// Active is cheap and called for every request: with no active rule the
// gateway builds no sample. Body reports whether an active rule reads the
// request body (phase 2), so the gateway reads the body prefix only then.
type WAFEmergencyChecker interface {
	EmergencyRulesActive(exclude []string) (active, body bool)
	CheckEmergency(s WAFSample, exclude []string) WAFEmergencyResult
}

// WAFEmergencyEventRecorder samples WAF emergency rule events apart from
// the per-rule budgets of customers' own rules: per rule and app, under a
// cap on all emergency events, so one exploit scan across many apps cannot
// fill the gateway's event queue.
type WAFEmergencyEventRecorder interface {
	SampleWAFEmergencyEvent(ruleID, appID string) bool
}

// WithWAFEmergencyChecker arms the in-path emergency rule check.
func (h *Handler) WithWAFEmergencyChecker(c WAFEmergencyChecker) *Handler {
	h.wafEmergency = c
	return h
}

// applyWAFEmergency runs the emergency check and answers 403 for a match by a
// block rule the app has not excluded (handled=true). body is shared with the
// app's kind=waf rules, so the body prefix is read at most once.
func (h *Handler) applyWAFEmergency(w http.ResponseWriter, r *http.Request, app App, body *wafInlineBody) bool {
	if h.wafEmergency == nil {
		return false
	}
	active, readsBody := h.wafEmergency.EmergencyRulesActive(app.WAFEmergencyExclusions)
	// The body prefix is read in-path only where edge_waf_inline_body is
	// released, as for kind=waf rules; elsewhere phase-2 rules see no body.
	readsBody = readsBody && h.edgeFeatureReleased(platformflags.EdgeWAFInlineBody, app)
	if !active {
		return false
	}
	sample := newWAFEmergencySample(r, app)
	if readsBody {
		var admit wafDecodeAdmit
		if b, ok := h.wafEmergency.(WAFEmergencyDecodeBudget); ok {
			admit = func() (bool, func(time.Duration)) { return b.AdmitEmergencyDecode(app.ID, sample.ClientIP) }
		}
		body.inspect(w, r, app, api.EdgeWAFEmergencyMaxBodyBytes, admit).apply(&sample)
	}
	res := h.wafEmergency.CheckEmergency(sample, app.WAFEmergencyExclusions)
	outcome := res.Outcome
	switch {
	case outcome == WAFInlineDetected:
		outcome = "matched"
	case res.Refuse:
		// "skipped" stays the checks that let a request through unchecked.
		outcome = "refused"
	}
	h.metrics.ObserveWAFEmergencyCheck(outcome, res.Seconds)
	if res.Outcome == WAFInlineSkipped {
		h.metrics.ObserveWAFEmergencySkip(app.ID, res.SkipReason)
	}
	if res.Spare {
		h.metrics.ObserveWAFEmergencySpare(app.ID)
	}
	if res.Refuse {
		writeWAFEmergencyNetworkLimited(w)
		return true
	}
	var block *WAFEmergencyMatch
	for i, m := range res.Matches {
		action, event := "observed", EdgeRuleEventDetected
		if m.Mode == api.EdgeWAFEmergencyModeBlock {
			action, event = "blocked", EdgeRuleEventBlocked
			if block == nil {
				block = &res.Matches[i]
			}
		}
		h.metrics.ObserveWAFEmergencyMatch(app.ID, m.ID, action)
		h.recordWAFEmergencyEvent(sample, m, event)
	}
	if block == nil {
		return false
	}
	api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeWAFBlocked, "Request blocked",
		"blocked by Gregale emergency rule "+block.ID+" ("+block.Reference+"): "+block.Title))
	return true
}

// writeWAFEmergencyNetworkLimited answers a request from a network over its
// share of the app's emergency check budget while a block rule applies.
func writeWAFEmergencyNetworkLimited(w http.ResponseWriter) {
	w.Header().Set("Retry-After", strconv.Itoa(api.EdgeWAFEmergencyNetworkRetryAfterSeconds))
	api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeWAFEmergencyNetworkLimited, "Too many requests from this network",
		"requests from this network to this app are arriving faster than Gregale's emergency rules can check them; retry after a moment").
		WithDocs("https://gregale.dev/docs/security#gregale-emergency-rules"))
}

func newWAFEmergencySample(r *http.Request, app App) WAFSample {
	sample := WAFSample{
		AppID: app.ID, AccountID: app.AccountID,
		RequestID: requestIDFrom(r),
		Method:    r.Method,
		Host:      r.Host,
		URI:       originalRequestURI(r),
		Proto:     r.Proto,
		// Not cloned: the check and its event recording run before the
		// request is proxied, while nothing else touches its headers.
		Header:  r.Header,
		country: wafSampleCountry(r.Context()),
	}
	if ip, ok := clientIPFromTrustedXFF(r); ok {
		sample.ClientIP = ip.String()
	}
	return sample
}

// recordWAFEmergencyEvent samples a match as a security event under the
// rule's UUID. The sampling budget is per rule and app, so one app's flood
// cannot use up the events another app's customer would see.
func (h *Handler) recordWAFEmergencyEvent(sample WAFSample, m WAFEmergencyMatch, outcome string) {
	rec, ok := h.edgeRuleHits.(WAFEventRecorder)
	if !ok {
		return
	}
	if er, ok := rec.(WAFEmergencyEventRecorder); ok {
		if !er.SampleWAFEmergencyEvent(m.RuleUUID, sample.AppID) {
			return
		}
	} else if !rec.SampleEdgeRuleDetection(m.RuleUUID + "/" + sample.AppID) {
		return
	}
	sample.RuleID = m.RuleUUID
	rec.RecordEdgeRuleEvent(NewWAFDetectionEvent(sample, outcome,
		WAFDetection{RuleIDs: []int{m.SecLangID}, Locations: m.Locations}, time.Now()))
}
