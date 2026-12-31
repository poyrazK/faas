// Package edgewaf evaluates kind=waf samples with the OWASP Core Rule Set
// through Coraza (ADR-831 step 1). Inspection is observe-only and runs off
// the request path: the gateway hands over a finished request's headers and
// body prefix, and a bounded worker pool scores it.
//
// Scoring is done here, not by CRS's blocking-evaluation rules, so per-rule
// exclusions and thresholds can vary per edge rule while one compiled rule
// set per paranoia level is shared by every app on the node.
package edgewaf

import (
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	coreruleset "github.com/corazawaf/coraza-coreruleset/v4"
	"github.com/corazawaf/coraza/v3"
	"github.com/corazawaf/coraza/v3/types"
	"github.com/corazawaf/coraza/v3/types/variables"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// CRS request-detection rules live in 911000–948999 (method enforcement,
// scanner detection, protocol enforcement/attack, and the attack families).
// IDs outside the range are initialization, paranoia skips, blocking
// evaluation, and correlation rules, which carry no detection of their own.
const (
	crsDetectionMin = 911000
	crsDetectionMax = 948999
	// maxCRSDetectionRules caps the rule_id label of
	// gateway_waf_rule_matches_total per app; TestRuleIDLabelIsBounded
	// checks the vendored CRS stays under it.
	maxCRSDetectionRules = 600
)

// Result is the scored outcome of one sample.
type Result struct {
	Score      int
	Detected   bool
	RuleIDs    []int
	Categories []string
	// Locations name where the scoring rules matched (ADR-831 amendment
	// 27), sorted; never the matched value.
	Locations []string
	// CookiesOnly is true when every scoring match was in a request cookie's
	// name or value: a page on another host of a shared apps domain can plant
	// such a cookie in a visitor's browser (ADR-831 amendment 18).
	CookiesOnly bool
	// Oversized is true when the URI was longer than a check scores
	// (api.EdgeWAFURIExceedsInspection, ADR-831 amendment 21) and that
	// alone made the request a detection: what was scored stayed below the
	// threshold.
	Oversized bool
}

// CRS assumes a website; platformPolicy and platformOverrides adapt it to a
// general compute platform (ADR-831 amendment 6), where which methods and
// body formats an app accepts is the app's business:
//
//   - REST methods are allowed. CRS allows GET, HEAD, POST and OPTIONS, so
//     911100 scored every PUT, PATCH and DELETE as critical.
//   - The content-type allow-list (920420) is dropped. It scored every
//     text/plain, octet-stream or NDJSON body as critical. So are the two
//     rules that score a body sent without a Content-Type (920340, 920640),
//     as Python's requests.post(url, data=json.dumps(...)) sends it. 920470
//     still flags a malformed Content-Type header.
//   - Content-Range, Expect and a Content-Encoding the checks decode are not
//     restricted headers (920450, amendment 28). It scored every compressed
//     or resumable upload and curl's large uploads as critical. Any other
//     Content-Encoding still is one: its body is not scored as the app
//     reads it. The pattern is api.EdgeWAFInlineBodyCodings'
//     (TestRestrictedHeaders).
//   - 921150 (CR/LF in an argument name) looks at query argument names
//     only. CRS parses a body of unknown type as URL-encoded so its rules
//     still see it (901340), which makes any multi-line body without "=" one
//     argument name containing a newline. The rule keeps its ID, so
//     exclude_rule_ids and the rule_id metric label are unchanged.
const (
	platformPolicy = `SecAction "id:900200,phase:1,pass,t:none,nolog,setvar:'tx.allowed_methods=GET HEAD POST OPTIONS PUT PATCH DELETE'"
SecAction "id:900250,phase:1,pass,t:none,nolog,setvar:'tx.restricted_headers_basic=/proxy/ /lock-token/ /if/ /x-http-method-override/ /x-http-method/ /x-method-override/ /x-middleware-subrequest/'"
SecRule REQUEST_HEADERS:Content-Encoding "!@rx ^[\s,]*(?:identity[\s,]*)*(?:(?:x-gzip|gzip|deflate|br)[\s]*(?:,[\s,]*(?:identity[\s,]*)*|$)){0,2}$" "id:900251,phase:1,pass,t:none,t:lowercase,nolog,setvar:'tx.restricted_headers_basic=%{tx.restricted_headers_basic} /content-encoding/'"`
	platformOverrides = `SecRuleRemoveById 920340 920420 920640
SecRuleRemoveById 921150
SecRule ARGS_GET_NAMES "@rx [\n\r]" "id:921150,phase:2,block,capture,t:none,msg:'HTTP Header Injection Attack via payload (CR/LF detected)',tag:'attack-protocol',tag:'paranoia-level/1',tag:'OWASP_CRS',tag:'OWASP_CRS/PROTOCOL-ATTACK',severity:'CRITICAL',setvar:'tx.http_violation_score=+%{tx.critical_anomaly_score}',setvar:'tx.inbound_anomaly_score_pl1=+%{tx.critical_anomaly_score}'"`
)

// engineOptions are engine settings that must not change a verdict, so
// tests can compare an engine with and without them.
type engineOptions struct {
	// rxPrefilter turns on Coraza's @rx pre-filter (SecRxPreFilter): at
	// load time each regex yields a minimum input length and literals any
	// match must contain, and an input without them skips the regex.
	rxPrefilter bool
	// ownRx loads CRS with @rx renamed to the gateway's @grx (rxop.go):
	// a pre-filter without corazawaf/coraza#1790, and results cached per
	// app (ADR-831 amendment 10).
	ownRx bool
}

// engine is the configuration the inspector compiles: @grx, whose verdicts
// match stock @rx on the CRS regression corpus
// (TestCRSRegressionCorpusOwnRxEquivalence). Coraza's own pre-filter stays
// off (TestRxPrefilterKnownFalseNegative).
var engine = engineOptions{ownRx: true}

// rootFS is the rule files the engine loads.
func (o engineOptions) rootFS() fs.FS {
	if o.ownRx {
		return rxRenameFS{coreruleset.FS}
	}
	return coreruleset.FS
}

// rules returns directives with @rx renamed when the engine uses @grx.
func (o engineOptions) rules(directives string) string {
	if o.ownRx {
		return rxRenamer.Replace(directives)
	}
	return directives
}

// directive returns the engine's directives, to follow
// coraza.conf-recommended (which sets SecRxPreFilter Off) and precede the
// rules they apply to.
func (o engineOptions) directive() string {
	if o.rxPrefilter {
		return "SecRxPreFilter On"
	}
	return "SecRxPreFilter Off"
}

// compile builds the Coraza WAF for one paranoia level. The directives keep
// CRS in detection-only mode, turn off audit logging and response
// inspection, and cap the request body at the largest sample a rule can ask
// for; the gateway has already cut each sample to its rule's size.
func compile(paranoiaLevel int) (coraza.WAF, error) {
	return compileWith(paranoiaLevel, engine)
}

func compileWith(paranoiaLevel int, opts engineOptions) (coraza.WAF, error) {
	directives := fmt.Sprintf(`Include @coraza.conf-recommended
%s
Include @crs-setup.conf.example
SecAction "id:900000,phase:1,pass,t:none,nolog,setvar:tx.blocking_paranoia_level=%d"
%s
Include @owasp_crs/*.conf
%s
SecRuleEngine DetectionOnly
SecAuditEngine Off
SecResponseBodyAccess Off
SecRequestBodyLimit %d
SecRequestBodyInMemoryLimit %d
SecRequestBodyLimitAction ProcessPartial`,
		opts.directive(), paranoiaLevel, platformPolicy, opts.rules(platformOverrides), api.MaxEdgeWAFInspectBodyBytes, api.MaxEdgeWAFInspectBodyBytes)
	waf, err := coraza.NewWAF(coraza.NewWAFConfig().WithRootFS(opts.rootFS()).WithDirectives(directives))
	if err != nil {
		return nil, fmt.Errorf("compile OWASP CRS at paranoia level %d: %w", paranoiaLevel, err)
	}
	return waf, nil
}

// txSeq numbers transactions so each ID is unique.
var txSeq atomic.Uint64

// evaluate runs one sample through waf and scores it against the sample's
// threshold and exclusions. The transaction ID names the app, which keys
// @grx's result cache (rxop.go).
func evaluate(waf coraza.WAF, s gateway.WAFSample) (Result, error) {
	tx := waf.NewTransactionWithID(rxTransactionID(s.AppID, txSeq.Add(1)))
	defer func() { _ = tx.Close() }()
	if err := processRequest(tx, s); err != nil {
		return Result{}, err
	}
	res := score(tx.MatchedRules(), s.ExcludeRuleIDs, s.ExcludeFields)
	res.Detected = res.Score >= s.AnomalyThreshold
	if s.Strict && api.EdgeWAFURIExceedsInspection(s.URI) {
		// Only the prefix was scored. Report it as warn and block would
		// treat it, so observe shows what block would refuse and a payload
		// past the cut does not go unreported (ADR-831 amendment 21).
		// Oversized (never boxes) only when the length alone made it a
		// detection: an attack scored in the prefix, headers or body still
		// counts as one (ADR-831 amendment 24).
		if !res.Detected {
			res.Oversized, res.CookiesOnly = true, false
		}
		res.Detected = true
		if !slices.Contains(res.Categories, api.EdgeWAFCategoryUninspectedURI) {
			res.Categories = append(res.Categories, api.EdgeWAFCategoryUninspectedURI)
			slices.Sort(res.Categories)
		}
	}
	tx.ProcessLogging()
	return res, nil
}

// processRequest feeds a sample's request line, headers and body prefix to
// tx and runs the request phases. The URI and headers are bounded as every
// check bounds them.
func processRequest(tx types.Transaction, s gateway.WAFSample) error {
	tx.ProcessConnection(s.ClientIP, 0, "", 0)
	tx.SetServerName(s.Host)
	tx.ProcessURI(boundURI(s.URI), s.Method, s.Proto)
	tx.AddRequestHeader("Host", s.Host)
	for name, values := range boundHeaders(s.Header) {
		for _, v := range values {
			tx.AddRequestHeader(name, v)
		}
	}
	tx.ProcessRequestHeaders()
	if len(s.Body) > 0 {
		if _, _, err := tx.WriteRequestBody(s.Body); err != nil {
			return fmt.Errorf("write request body: %w", err)
		}
	}
	if _, err := tx.ProcessRequestBody(); err != nil {
		return fmt.Errorf("process request body: %w", err)
	}
	return nil
}

// boundURI returns the URI a check scores: at most its first
// api.EdgeWAFMaxInspectURIBytes (ADR-831 amendment 21), cut neither inside a
// UTF-8 sequence nor inside a %XX escape, so the check never scores an
// encoding the client did not send. The gateway refuses a longer URI under
// warn and block before any check runs; a sampled check scores the prefix
// and reports the URI as uninspected (evaluate). The bytes are kept as sent
// (no safetext.Clean), so rules that look for NUL or invalid encodings still
// see them. A path alone past the bound leaves no query to score.
func boundURI(uri string) string {
	if len(uri) <= api.EdgeWAFMaxInspectURIBytes {
		return uri
	}
	cut := api.EdgeWAFMaxInspectURIBytes
	for back := 0; back < utf8.UTFMax-1 && cut > 0 && !utf8.RuneStart(uri[cut]); back++ {
		cut--
	}
	// uri[cut] starts the dropped part; a '%' in the two bytes before it
	// starts an escape the cut would split.
	for _, back := range []int{1, 2} {
		if cut-back >= 0 && uri[cut-back] == '%' {
			cut -= back
			break
		}
	}
	return uri[:cut]
}

// boundHeaders returns the headers a check scores: each value cut to
// api.EdgeWAFMaxInspectHeaderValueBytes, and at most
// api.EdgeWAFMaxInspectHeaderBytes of names and values in all, in name order
// (ADR-831 amendment 19). Cookie headers are split into one value per cookie
// first (api.EdgeWAFInspectHeaders, amendment 20), so a long Cookie header is
// bounded per cookie. Headers within both bounds are returned as they are.
func boundHeaders(h http.Header) http.Header {
	h = api.EdgeWAFInspectHeaders(h)
	total, within := 0, true
	for name, values := range h {
		for _, v := range values {
			total += len(name) + len(v)
			within = within && len(v) <= api.EdgeWAFMaxInspectHeaderValueBytes
		}
	}
	if within && total <= api.EdgeWAFMaxInspectHeaderBytes {
		return h
	}
	out := make(http.Header, len(h))
	left := api.EdgeWAFMaxInspectHeaderBytes
	for _, name := range slices.Sorted(maps.Keys(h)) {
		for _, v := range h[name] {
			room := min(api.EdgeWAFMaxInspectHeaderValueBytes, left-len(name))
			if room <= 0 {
				return out
			}
			if len(v) > room {
				v = safetext.Truncate(v, room)
			}
			out[name] = append(out[name], v)
			left -= len(name) + len(v)
		}
	}
	return out
}

// score sums CRS anomaly points for detection rules that are not excluded.
// Points follow CRS defaults: critical 5, error 4, warning 3, notice 2.
func score(matched []types.MatchedRule, exclude []int, excludeFields []api.EdgeWAFFieldExclusion) Result {
	var res Result
	res.CookiesOnly = true
	for _, m := range matched {
		rule := m.Rule()
		id := rule.ID()
		if id < crsDetectionMin || id > crsDetectionMax {
			continue
		}
		if _, excluded := slices.BinarySearch(exclude, id); excluded {
			continue
		}
		if len(excludeFields) > 0 && matchedOnlyInExcludedFields(m, excludeFields) {
			continue
		}
		points := severityPoints(rule.Severity())
		if points == 0 {
			continue
		}
		res.Score += points
		res.CookiesOnly = res.CookiesOnly && matchedOnlyInCookies(m)
		res.RuleIDs = append(res.RuleIDs, id)
		res.Locations = addMatchLocations(res.Locations, m.MatchedDatas())
		for _, c := range categories(rule.Tags()) {
			if !slices.Contains(res.Categories, c) {
				res.Categories = append(res.Categories, c)
			}
		}
	}
	slices.Sort(res.RuleIDs)
	res.RuleIDs = slices.Compact(res.RuleIDs)
	slices.Sort(res.Categories)
	res.Locations = sortedLocations(res.Locations)
	res.CookiesOnly = res.CookiesOnly && res.Score > 0
	return res
}

// matchedOnlyInExcludedFields reports whether every part of the request m
// matched is a field excluded for its rule (ADR-831 amendment 30). A match
// anywhere else, or in a field the engine cannot name, still scores.
// Variables a chained rule sets itself (TX, MATCHED_VAR) say nothing about
// where the match was.
func matchedOnlyInExcludedFields(m types.MatchedRule, excluded []api.EdgeWAFFieldExclusion) bool {
	id, inRequest := m.Rule().ID(), false
	for _, d := range m.MatchedDatas() {
		loc := matchLocation(d)
		if loc == "" {
			if !ruleSetVariable(d.Variable()) {
				return false
			}
			continue
		}
		if !api.EdgeWAFFieldExcluded(excluded, id, loc) {
			return false
		}
		inRequest = true
	}
	return inRequest
}

// ruleSetVariable reports whether v is a variable rules set rather than a
// part of the request.
func ruleSetVariable(v variables.RuleVariable) bool {
	switch v {
	case variables.TX, variables.MatchedVar, variables.MatchedVarName, variables.MatchedVars, variables.MatchedVarsNames:
		return true
	}
	return false
}

// matchedOnlyInCookies reports whether every variable m matched was a
// request cookie's name or value.
func matchedOnlyInCookies(m types.MatchedRule) bool {
	data := m.MatchedDatas()
	if len(data) == 0 {
		return false
	}
	for _, d := range data {
		if v := d.Variable(); v != variables.RequestCookies && v != variables.RequestCookiesNames {
			return false
		}
	}
	return true
}

func severityPoints(s types.RuleSeverity) int {
	switch s {
	case types.RuleSeverityCritical:
		return 5
	case types.RuleSeverityError:
		return 4
	case types.RuleSeverityWarning:
		return 3
	case types.RuleSeverityNotice:
		return 2
	}
	return 0
}

// crsCategories maps CRS "attack-*" tags to the bounded metric label set.
// The keys are the attack tags used by CRS v4.25.
var crsCategories = map[string]string{
	"attack-sqli":               "sqli",
	"attack-xss":                "xss",
	"attack-rce":                "rce",
	"attack-lfi":                "lfi",
	"attack-rfi":                "rfi",
	"attack-ssrf":               "ssrf",
	"attack-ssti":               "ssti",
	"attack-injection-php":      "php",
	"attack-injection-java":     "java",
	"attack-injection-generic":  "generic",
	"attack-generic":            "generic",
	"attack-protocol":           "protocol",
	"attack-deprecated-header":  "protocol",
	"attack-multipart-header":   "multipart",
	"attack-reputation-scanner": "scanner",
	"attack-fixation":           "session_fixation",
}

func categories(tags []string) []string {
	var out []string
	for _, tag := range tags {
		if !strings.HasPrefix(tag, "attack-") {
			continue
		}
		c, ok := crsCategories[tag]
		if !ok {
			c = "other"
		}
		out = append(out, c)
	}
	return out
}
