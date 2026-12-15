package edgewaf

// WAF emergency rules (ADR-20261202210153): operator SecLang rules checked
// in-path for every app. CompileEmergency checks each rule's frame (one
// SecRule, its GM id, request phases, no actions or operators that act
// beyond matching) and compiles the active rules into one engine; Check runs
// a request through it. The engine runs DetectionOnly: a match never
// disrupts here, the gateway decides from the rule's mode.

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	coreruleset "github.com/corazawaf/coraza-coreruleset/v4"
	"github.com/corazawaf/coraza/v3"
	"github.com/corazawaf/coraza/v3/types"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

// EmergencyMatch is one active emergency rule a request matched.
type EmergencyMatch struct {
	Rule api.EdgeWAFEmergencyRule
	// UUID is the rule_id its event is recorded under.
	UUID string
	// Locations name where it matched (ADR-831 amendment 27).
	Locations []string
}

// EmergencyEngine is a compiled emergency rule set. The zero value and nil
// match nothing.
type EmergencyEngine struct {
	waf coraza.WAF
	// rawWAF holds the phase-2 rules for the raw pass over a body past the
	// parsed check's bound (amendment 7); nil without phase-2 rules.
	rawWAF coraza.WAF
	byID   map[int]api.EdgeWAFEmergencyRule
	active int
	// activeIDs are the GM ids of the rules in observe or block, and
	// bodyIDs those of them in phase 2 (the request body).
	activeIDs []string
	bodyIDs   []string
	// blockIDs are those of them in block.
	blockIDs []string
	// version is the edge_waf_emergency_rules version it was compiled
	// from; 0 when unknown.
	version int64
}

// Active is the number of rules in observe or block.
func (e *EmergencyEngine) Active() int {
	if e == nil {
		return 0
	}
	return e.active
}

// CompileEmergency validates set and compiles its active rules. A rule that
// is off is framed and compiled too (and then dropped), so switching it on
// cannot fail on every gateway; an error names the rule.
func CompileEmergency(set api.EdgeWAFEmergencyRuleSet) (*EmergencyEngine, error) {
	if prob := set.Validate(); prob != nil {
		return nil, errors.New(prob.Detail)
	}
	e := &EmergencyEngine{byID: map[int]api.EdgeWAFEmergencyRule{}}
	var rules, bodyRules []string
	for _, r := range set.Rules {
		phase, err := api.EdgeWAFEmergencyRuleFrame(r)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.ID, err)
		}
		if !r.Active() {
			if err := compileEmergencyRules([]string{r.Rule}); err != nil {
				return nil, fmt.Errorf("%s: %w", r.ID, err)
			}
			continue
		}
		e.byID[r.SecLangID()] = r
		e.active++
		e.activeIDs = append(e.activeIDs, r.ID)
		if phase == 2 {
			e.bodyIDs = append(e.bodyIDs, r.ID)
			bodyRules = append(bodyRules, r.Rule)
		}
		if r.Mode == api.EdgeWAFEmergencyModeBlock {
			e.blockIDs = append(e.blockIDs, r.ID)
		}
		rules = append(rules, r.Rule)
	}
	if e.active == 0 {
		return e, nil
	}
	waf, err := newEmergencyWAF(rules)
	if err != nil {
		return nil, err
	}
	e.waf = waf
	if len(bodyRules) > 0 {
		if e.rawWAF, err = newEmergencyRawWAF(bodyRules, engine); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// newEmergencyWAF compiles rules into a Coraza WAF that only detects, with
// the inspector's engine options: @rx runs as @grx, whose pre-filter skips
// the regex for a value without the literals any match needs (a 50-rule set
// spends most of a check in regexes that cannot match), with verdicts equal
// to stock @rx (TestEmergencyGrxEquivalence).
func newEmergencyWAF(rules []string) (coraza.WAF, error) {
	return newEmergencyWAFWith(rules, engine)
}

// emergencyBodyAsRaw makes the emergency engine see every body it does not
// parse as JSON, a form or multipart as raw text in REQUEST_BODY. An XML
// body is read raw instead of parsed (coraza.conf-recommended's rule 200000
// picks the XML parser, which drops every value of a body with one syntax
// error, so a stray end tag would hide a payload), and a body under a
// Content-Type no parser claims (text/plain, octet-stream, none) gets
// REQUEST_BODY set as well. Rules read such bodies through REQUEST_BODY;
// t:htmlEntityDecode undoes XML entities. Only the emergency engine does
// this: customers' kind=waf rules keep CRS's parsing.
const emergencyBodyAsRaw = `SecRule REQUEST_HEADERS:Content-Type "@rx ^(?:application/(?:[a-z0-9.+-]*\+)?xml|text/xml)" "id:200100,phase:1,t:none,t:lowercase,pass,nolog,ctl:requestBodyProcessor=RAW"
SecAction "id:200101,phase:1,pass,nolog,ctl:forceRequestBodyVariable=On"`

// emergencyRawBody makes every body raw text in REQUEST_BODY, whatever its
// Content-Type, for the raw pass over a body past the parsed check's bound
// (amendment 7): one value per rule, however many fields the body has.
const emergencyRawBody = `SecAction "id:200102,phase:1,pass,nolog,ctl:requestBodyProcessor=RAW"`

func newEmergencyWAFWith(rules []string, opts engineOptions) (coraza.WAF, error) {
	return newEmergencyWAFBody(rules, opts, api.EdgeWAFMaxInlineBodyBytes, emergencyBodyAsRaw)
}

// newEmergencyRawWAF compiles the phase-2 rules for the raw pass.
func newEmergencyRawWAF(rules []string, opts engineOptions) (coraza.WAF, error) {
	return newEmergencyWAFBody(rules, opts, api.EdgeWAFEmergencyMaxBodyBytes, emergencyRawBody)
}

func newEmergencyWAFBody(rules []string, opts engineOptions, bodyLimit int, bodyDirectives string) (coraza.WAF, error) {
	directives := fmt.Sprintf(`Include @coraza.conf-recommended
SecRuleEngine DetectionOnly
SecAuditEngine Off
SecResponseBodyAccess Off
SecRequestBodyLimit %d
SecRequestBodyInMemoryLimit %d
SecRequestBodyLimitAction ProcessPartial
%s`, bodyLimit, bodyLimit, opts.rules(bodyDirectives+"\n"+strings.Join(rules, "\n")))
	waf, err := coraza.NewWAF(coraza.NewWAFConfig().WithRootFS(coreruleset.FS).WithDirectives(directives))
	if err != nil {
		return nil, fmt.Errorf("compile WAF emergency rules: %w", err)
	}
	return waf, nil
}

// compileEmergencyRules only checks that rules compile.
func compileEmergencyRules(rules []string) error {
	_, err := newEmergencyWAF(rules)
	return err
}

// Check returns the active rules s matches, leaving out the GM ids in
// exclude (the app's exclusions).
func (e *EmergencyEngine) Check(s gateway.WAFSample, exclude []string) ([]EmergencyMatch, error) {
	if e == nil || e.waf == nil {
		return nil, nil
	}
	tx := e.waf.NewTransactionWithID(rxTransactionID(s.AppID, txSeq.Add(1)))
	defer func() { _ = tx.Close() }()
	// A body that fails to process must not lose what the phases that ran
	// matched: a header match of a block rule still refuses the request.
	procErr := processRequest(tx, s)
	return e.matches(tx, exclude, nil), procErr
}

// CheckRawBody runs the phase-2 rules over body as one raw value (amendment
// 7), adding their matches to found. Only the body is given, so the
// header and URI parts of the rules, already scored by Check, cannot match
// twice.
func (e *EmergencyEngine) CheckRawBody(s gateway.WAFSample, body []byte, exclude []string, found []EmergencyMatch) ([]EmergencyMatch, error) {
	if e == nil || e.rawWAF == nil || len(body) == 0 {
		return found, nil
	}
	tx := e.rawWAF.NewTransactionWithID(rxTransactionID(s.AppID, txSeq.Add(1)))
	defer func() { _ = tx.Close() }()
	raw := gateway.WAFSample{AppID: s.AppID, Method: s.Method, Host: s.Host, URI: "/", Proto: s.Proto, Header: http.Header{}, ClientIP: s.ClientIP, Body: body}
	procErr := processRequest(tx, raw)
	return e.matches(tx, exclude, found), procErr
}

// matches adds tx's matches of active rules not in exclude to found, once
// per rule.
func (e *EmergencyEngine) matches(tx types.Transaction, exclude []string, found []EmergencyMatch) []EmergencyMatch {
	for _, m := range tx.MatchedRules() {
		r, ok := e.byID[m.Rule().ID()]
		if !ok || slices.Contains(exclude, r.ID) || slices.ContainsFunc(found, func(x EmergencyMatch) bool { return x.Rule.ID == r.ID }) {
			continue
		}
		found = append(found, EmergencyMatch{Rule: r, UUID: api.EdgeWAFEmergencyRuleUUID(r.ID),
			Locations: sortedLocations(addMatchLocations(nil, m.MatchedDatas()))})
	}
	return found
}

// EmergencyRules holds the compiled WAF emergency rule set. The runtime
// config watcher sets it and an Inspector reads it, so it can be made before
// either exists. The zero value has no rules.
type EmergencyRules struct {
	engine atomic.Pointer[EmergencyEngine]
	log    *slog.Logger
}

// NewEmergencyRules returns an empty set that logs each apply to log.
func NewEmergencyRules(log *slog.Logger) *EmergencyRules {
	if log == nil {
		log = slog.Default()
	}
	return &EmergencyRules{log: log}
}

// Set compiles the edge_waf_emergency_rules runtime config value and makes
// it the set checks run. A value that does not compile is refused whole and
// the previous set stays, so the gateway's apply receipt reports the failure
// (ADR-20261202210153 decision 4).
func (r *EmergencyRules) Set(raw json.RawMessage) error {
	return r.SetVersion(raw, 0)
}

// SetVersion is Set for the stored version version, which Running reports.
func (r *EmergencyRules) SetVersion(raw json.RawMessage, version int64) error {
	set, err := api.ParseEdgeWAFEmergencyRuleSet(raw)
	if err != nil {
		return err
	}
	e, err := CompileEmergency(set)
	if err != nil {
		return err
	}
	e.version = version
	r.engine.Store(e)
	if r.log != nil {
		r.log.Info("edge waf emergency rules applied", "version", version, "rules", len(set.Rules), "active", e.Active())
	}
	return nil
}

// Running is the version of the set checks run, and whether any set was
// loaded since the gateway started.
func (r *EmergencyRules) Running() (int64, bool) {
	e := r.load()
	if e == nil {
		return 0, false
	}
	return e.version, true
}

func (r *EmergencyRules) load() *EmergencyEngine {
	if r == nil {
		return nil
	}
	return r.engine.Load()
}

// WithEmergencyRules makes the Inspector check rules in-path
// (gateway.WAFEmergencyChecker).
func (i *Inspector) WithEmergencyRules(r *EmergencyRules) *Inspector {
	i.emergency = r
	return i
}

// EmergencyRulesActive implements gateway.WAFEmergencyChecker: whether a
// rule the app has not excluded is active, and whether one of those reads
// the body, so an app that excluded every phase-2 rule is not made to have
// its body read.
func (i *Inspector) EmergencyRulesActive(exclude []string) (active, body bool) {
	e := i.emergency.load()
	if e.Active() == 0 {
		return false, false
	}
	return anyNotExcluded(e.activeIDs, exclude), anyNotExcluded(e.bodyIDs, exclude)
}

// anyNotExcluded reports whether ids has an id exclude does not list. It is
// on every request's path, so it allocates nothing.
func anyNotExcluded(ids, exclude []string) bool {
	for _, id := range ids {
		if !slices.Contains(exclude, id) {
			return true
		}
	}
	return false
}

// CheckEmergency implements gateway.WAFEmergencyChecker. Emergency checks
// have their own slots and per-app budget, apart from kind=waf checks, so an
// active emergency rule never makes an app's own block rule skip more often.
// A check that finds no slot, or whose app has spent its emergency budget, is
// skipped and the request passes.
func (i *Inspector) CheckEmergency(s gateway.WAFSample, exclude []string) gateway.WAFEmergencyResult {
	e := i.emergency.load()
	if e.Active() == 0 {
		return gateway.WAFEmergencyResult{Outcome: gateway.WAFInlineClean}
	}
	// The parsed check scores the bounded prefix; a body past it is also
	// scanned raw, whole up to EdgeWAFEmergencyMaxBodyBytes (amendment 7).
	full := s.Body[:min(len(s.Body), api.EdgeWAFEmergencyMaxBodyBytes)]
	if len(s.Body) > api.EdgeWAFMaxInlineBodyBytes {
		s.Body, s.BodyTruncated = s.Body[:api.EdgeWAFMaxInlineBodyBytes], true
	}
	if b, cut := boundBodyFields(s.Body, s.Header.Get("Content-Type"), api.EdgeWAFMaxInlineBodyFields); cut {
		s.Body, s.BodyTruncated = b, true
	}
	if len(full) == len(s.Body) {
		full = nil
	}
	// A body the gateway decoded is also scanned raw as sent, since the app
	// may not decode it (amendment 9).
	sent := s.SentBody[:min(len(s.SentBody), api.EdgeWAFEmergencyMaxBodyBytes)]
	estimate := estimateEmergency() + estimateEmergencyRawMsPerKiB*float64(len(full)+len(sent))/1024
	network := emergencyNetworkKey(s.AppID, s.ClientIP)
	// A network over its share of the app's budget or, while every slot is
	// busy, of the slots is refused, not waved through, while a block rule
	// applies: otherwise a flood from it would carry its exploit past the
	// check (ADR-20261202210153 amendments 4 and 5).
	refuseNetwork := func() gateway.WAFEmergencyResult {
		return gateway.WAFEmergencyResult{Outcome: gateway.WAFInlineSkipped, SkipReason: gateway.WAFInlineSkipNetworkBudget,
			Refuse: anyNotExcluded(e.blockIDs, exclude)}
	}
	adm := i.admitEmergencyKeys(s.AppID, emergencyKeys{network: network, aggregate: emergencyAggregateKey(s.AppID, s.ClientIP)}, estimate)
	if reason := adm.reason; reason != "" {
		if reason == gateway.WAFInlineSkipNetworkBudget {
			return refuseNetwork()
		}
		return gateway.WAFEmergencyResult{Outcome: gateway.WAFInlineSkipped, SkipReason: reason}
	}
	start := time.Now()
	tenant := inlineTenant(s)
	ok, overShare, overNetwork := i.emergencySlots.acquireFor(tenant, network, i.inlineWait)
	if !ok {
		i.settleEmergency(s.AppID, adm, estimate, 0)
		if overNetwork {
			return refuseNetwork()
		}
		reason := gateway.WAFInlineSkipBusy
		if overShare {
			reason = gateway.WAFInlineSkipAccountShare
		}
		return gateway.WAFEmergencyResult{Outcome: gateway.WAFInlineSkipped, SkipReason: reason}
	}
	defer i.emergencySlots.releaseFor(tenant, network)
	checkStart := time.Now()
	matches, err := e.Check(s, exclude)
	for _, body := range [][]byte{full, sent} {
		if len(body) > 0 {
			var rawErr error
			matches, rawErr = e.CheckRawBody(s, body, exclude, matches)
			err = errors.Join(err, rawErr)
		}
	}
	i.settleEmergency(s.AppID, adm, estimate, time.Since(checkStart))
	res := emergencyResult(matches, err, time.Since(start).Seconds())
	res.Spare = adm.spare
	return res
}

// emergencyResult is a check's outcome. Matches win over an error: an error
// processing the body leaves what the earlier phases matched to act on.
func emergencyResult(matches []EmergencyMatch, err error, seconds float64) gateway.WAFEmergencyResult {
	out := gateway.WAFEmergencyResult{Seconds: seconds, Outcome: gateway.WAFInlineClean}
	switch {
	case len(matches) > 0:
		out.Outcome = gateway.WAFInlineDetected
		for _, m := range matches {
			out.Matches = append(out.Matches, gateway.WAFEmergencyMatch{
				ID: m.Rule.ID, Title: m.Rule.Title, Reference: m.Rule.Reference, Mode: m.Rule.Mode,
				RuleUUID: m.UUID, SecLangID: m.Rule.SecLangID(), Locations: m.Locations,
			})
		}
	case err != nil:
		out.Outcome = gateway.WAFInlineError
	}
	return out
}

// emergencyKeys are a check's client budget keys: its network (/24, IPv6
// /48) and, for IPv6, the /32 holding it ("" otherwise).
type emergencyKeys struct {
	network, aggregate string
}

// emergencyAdmission is an admitted check's charges, for settle: reason is
// "" when the check may run, else why it is skipped.
type emergencyAdmission struct {
	reason             string
	network, aggregate string
	// spare: the node's spare budget paid, not the app's (amendment 8).
	spare bool
}

// admitEmergency is admitEmergencyKeys for a check with no IPv6 /32.
func (i *Inspector) admitEmergency(appID, network string, estimateMs float64) string {
	return i.admitEmergencyKeys(appID, emergencyKeys{network: network}, estimateMs).reason
}

// admitEmergencyKeys charges the check to the client network's share (when
// the client address is known), while the app is under pressure to its
// IPv6 /32's (a fixed EdgeWAFEmergencyIPv6AggregateNetworks networks' worth
// of the usual share, not the fair split: a /32 of real users stays well
// clear of it whatever floods the app, and it keeps the /32 out of the
// fair share's network count), and then to the app's budget or, once that
// is spent, to the gateway's spare budget. A network or /32 over its share
// is stopped before it
// spends the app's budget; a check refused later gives back what it was
// charged.
// AdmitEmergencyDecode implements gateway.WAFEmergencyDecodeBudget: a body
// is decoded while the app's emergency budget (or the spare) and the client
// network's share have a balance, and the decode is charged to them
// (ADR-20261202210153 amendment 10).
func (i *Inspector) AdmitEmergencyDecode(appID, clientIP string) (bool, func(time.Duration)) {
	adm := i.admitEmergencyKeys(appID, emergencyKeys{network: emergencyNetworkKey(appID, clientIP), aggregate: emergencyAggregateKey(appID, clientIP)}, 0)
	if adm.reason != "" {
		return false, nil
	}
	return true, func(took time.Duration) { i.settleEmergency(appID, adm, 0, took) }
}

func (i *Inspector) admitEmergencyKeys(appID string, k emergencyKeys, estimateMs float64) emergencyAdmission {
	i.emergencyMu.Lock()
	defer i.emergencyMu.Unlock()
	now := i.now()
	var adm emergencyAdmission
	if k.network != "" {
		if !i.emergencyNetworkBudgets.admitAt(k.network, now, estimateMs, i.emergencyNetworkShare(appID, k.network, now)) {
			return emergencyAdmission{reason: gateway.WAFInlineSkipNetworkBudget}
		}
		adm.network = k.network
	}
	if k.aggregate != "" && emergencyUnderPressure(i.emergencyBudgets.balance(appID, now)) {
		if !i.emergencyAggregateBudgets.admit(k.aggregate, now, estimateMs) {
			i.refundEmergency(adm, now, estimateMs)
			return emergencyAdmission{reason: gateway.WAFInlineSkipNetworkBudget}
		}
		adm.aggregate = k.aggregate
	}
	if !i.emergencyBudgets.admit(appID, now, estimateMs) {
		if !i.emergencySpare.admit(now, estimateMs) {
			i.refundEmergency(adm, now, estimateMs)
			return emergencyAdmission{reason: gateway.WAFInlineSkipBudget}
		}
		adm.spare = true
	}
	return adm
}

// refundEmergency gives a refused check's network charges back. Called with
// emergencyMu held.
func (i *Inspector) refundEmergency(adm emergencyAdmission, now time.Time, estimateMs float64) {
	i.settleNetworks(adm, now, estimateMs, 0)
}

// settleNetworks trues up a check's network and /32 charges. Called with
// emergencyMu held.
func (i *Inspector) settleNetworks(adm emergencyAdmission, now time.Time, estimateMs float64, took time.Duration) {
	if adm.network != "" {
		i.emergencyNetworkBudgets.settle(adm.network, now, estimateMs, took)
	}
	if adm.aggregate != "" {
		i.emergencyAggregateBudgets.settle(adm.aggregate, now, estimateMs, took)
	}
}

// emergencyNetworkShare is network's share of appID's emergency budget: the
// usual fifth or, while the app is under pressure and the network is one
// of the app's active networks, its fair share of the app's rate among them
// (amendment 6). A flood spread over many networks is then refused network
// by network before it spends the checks of the app's lighter clients, and
// a network sending too little to count keeps the usual fifth. Called with
// emergencyMu held.
func (i *Inspector) emergencyNetworkShare(appID, network string, now time.Time) budgetRate {
	act := i.emergencyActive.seen(appID, network, now)
	if !act.counted || !emergencyUnderPressure(i.emergencyBudgets.balance(appID, now)) {
		return emergencyNetworkRate
	}
	return fairNetworkRate(act.active, act.lightPerSecond*estimateEmergency())
}

// settleEmergency trues up the budgets admission charged to the measured
// time (zero for a check that did not run).
func (i *Inspector) settleEmergency(appID string, adm emergencyAdmission, estimateMs float64, took time.Duration) {
	i.emergencyMu.Lock()
	defer i.emergencyMu.Unlock()
	now := i.now()
	if adm.spare {
		i.emergencySpare.settle(now, estimateMs, float64(took)/float64(time.Millisecond))
	} else {
		i.emergencyBudgets.settle(appID, now, estimateMs, took)
	}
	i.settleNetworks(adm, now, estimateMs, took)
}

// emergencyAggregateKey is the budget key of an IPv6 client's /32 on the
// app, "" for IPv4 or an unknown address (amendment 8).
func emergencyAggregateKey(appID, clientIP string) string {
	addr, err := netip.ParseAddr(clientIP)
	if err != nil {
		return ""
	}
	if addr = addr.Unmap(); addr.Is4() {
		return ""
	}
	prefix, err := addr.Prefix(api.EdgeWAFEmergencyIPv6AggregatePrefixBits)
	if err != nil {
		return ""
	}
	return appID + "|" + prefix.String()
}

// emergencyNetworkKey is the budget key of the client's network on the
// app: its /24, or /48 for IPv6, so one host cannot multiply its share by
// changing addresses within its allocation. "" when the address is unknown
// or unparsable: such a check is charged to the app's budget alone.
func emergencyNetworkKey(appID, clientIP string) string {
	addr, err := netip.ParseAddr(clientIP)
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	bits := 48
	if addr.Is4() {
		bits = 24
	}
	prefix, err := addr.Prefix(bits)
	if err != nil {
		return ""
	}
	return appID + "|" + prefix.String()
}
