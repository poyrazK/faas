package edgerules

// ADR-831 amendment 13: the WAF false-positive review and one-step
// exclusions.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// wafReviewDefaultSince is the review window when the query names none,
// still capped by the plan's event window.
const wafReviewDefaultSince = "7d"

// GET /v1/apps/{slug}/edge-rules/waf-review?rule=&since=
func (s *Service) GetEdgeWAFReview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	store, ok := s.Host.Store().(state.EdgeRuleEventStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("edge-rule events are unavailable"))
		return
	}
	query, prob := WAFReviewQuery(r, acct.Plan, app.ID, time.Now().UTC())
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	rules, err := s.Host.Store().ListEdgeRulesForApp(r.Context(), app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read edge rules"))
		return
	}
	review, err := ReviewWAFDetections(r.Context(), store, query, rules, EmergencyRuleUUIDs(s.wafEmergencyRules(r.Context())))
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read edge-rule events"))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, review)
}

// ReviewWAFDetections reads the detections query selects and reviews them
// against the app's rules. Unless the query names one rule, it reads the
// app's other rules' detections first and the WAF emergency rules'
// (emergencyRuleIDs, their event rule ids, plus any the app excludes) after,
// under one bound: a fleet-wide exploit scan's emergency matches cannot push
// the app's own detections out of the review (ADR-20261202210153).
func ReviewWAFDetections(ctx context.Context, store state.EdgeRuleEventStore, query state.EdgeRuleEventQuery, rules []state.EdgeRule, emergencyRuleIDs []string) (api.EdgeWAFReviewResponse, error) {
	rules, excluded, err := withEmergencyExclusions(ctx, store, query.AppID, rules)
	if err != nil {
		return api.EdgeWAFReviewResponse{}, err
	}
	ids, err := reviewEmergencyRuleIDs(ctx, store, query, emergencyRuleIDs, excluded)
	if err != nil {
		return api.EdgeWAFReviewResponse{}, err
	}
	events, truncated, err := wafReviewEventsOwnFirst(ctx, store, query, ids)
	if err != nil {
		return api.EdgeWAFReviewResponse{}, err
	}
	return WAFReview(query.Since, events, rules, truncated), nil
}

// withEmergencyExclusions adds, for each WAF emergency rule the app
// excludes (ADR-20261202210153 decision 6), a stand-in rule under the
// emergency rule's UUID that excludes its SecLang id, so the review names
// the group and marks it excluded like a CRS exclusion. It also returns
// those UUIDs, so the review reads their events even after the rule is
// retired.
func withEmergencyExclusions(ctx context.Context, store state.EdgeRuleEventStore, appID string, rules []state.EdgeRule) ([]state.EdgeRule, []string, error) {
	es, ok := store.(state.WAFEmergencyExclusionReader)
	if !ok || appID == "" {
		return rules, nil, nil
	}
	excl, err := es.ListAppWAFEmergencyExclusions(ctx, appID)
	if err != nil {
		return nil, nil, fmt.Errorf("edgerules: read waf emergency exclusions: %w", err)
	}
	out := slices.Clip(rules)
	ids := make([]string, 0, len(excl))
	for _, x := range excl {
		id := api.EdgeWAFEmergencyRuleUUID(x.RuleID)
		ids = append(ids, id)
		out = append(out, state.EdgeRule{
			ID: id, Name: api.EdgeWAFEmergencyRuleLabel(x.RuleID), Kind: state.EdgeRuleKindWAF,
			Action: state.EdgeRuleAction{WAF: &state.EdgeRuleWAFAction{ExcludeRuleIDs: []int{api.EdgeWAFEmergencyRule{ID: x.RuleID}.SecLangID()}}},
		})
	}
	return out, ids, nil
}

// WAFReviewQuery validates the review's query string (rule, since) against
// the plan window.
func WAFReviewQuery(r *http.Request, plan api.Plan, appID string, now time.Time) (state.EdgeRuleEventQuery, *api.Problem) {
	q := r.URL.Query()
	return wafReviewQuery(plan, appID, q.Get("rule"), cmp.Or(q.Get("since"), wafReviewDefaultSince), now)
}

// DefaultWAFReviewQuery is the review of every rule over the default window.
func DefaultWAFReviewQuery(plan api.Plan, appID string, now time.Time) state.EdgeRuleEventQuery {
	q, _ := wafReviewQuery(plan, appID, "", wafReviewDefaultSince, now)
	return q
}

// wafReviewQuery builds the read; Outcome is set per read by
// wafReviewEvents. rule may also name a WAF emergency rule by its GM id
// (ADR-20261202210153 amendment 3), read as its event rule id.
func wafReviewQuery(plan api.Plan, appID, ruleID, rawSince string, now time.Time) (state.EdgeRuleEventQuery, *api.Problem) {
	if _, ok := api.EdgeWAFEmergencyNumber(strings.ToUpper(ruleID)); ok {
		ruleID = api.EdgeWAFEmergencyRuleUUID(strings.ToUpper(ruleID))
	}
	out := state.EdgeRuleEventQuery{AppID: appID, RuleID: ruleID, Limit: api.EdgeWAFReviewMaxEvents + 1}
	if out.RuleID != "" {
		if _, err := uuid.Parse(out.RuleID); err != nil {
			return out, api.ErrValidation("rule must be an edge rule id or a Gregale emergency rule id (GM-NNNN)")
		}
	}
	since, err := parseEdgeRuleEventsSince(rawSince)
	if err != nil {
		return out, api.ErrValidation(err.Error())
	}
	window := time.Duration(api.MustLimitsFor(plan).EdgeRuleEventsWindowHours) * time.Hour
	out.Since = now.Add(-min(since, window))
	return out, nil
}

// wafReviewEvents reads the newest EdgeWAFReviewMaxEvents detections of
// each outcome and reports whether any outcome had more.
func wafReviewEvents(ctx context.Context, store state.EdgeRuleEventStore, q state.EdgeRuleEventQuery) ([]state.EdgeRuleEvent, bool, error) {
	return wafDetectionsByOutcome(ctx, store.ListEdgeRuleEvents, q)
}

func wafDetectionsByOutcome(ctx context.Context, list func(context.Context, state.EdgeRuleEventQuery) ([]state.EdgeRuleEvent, error), q state.EdgeRuleEventQuery) ([]state.EdgeRuleEvent, bool, error) {
	var all []state.EdgeRuleEvent
	truncated := false
	for _, outcome := range []string{state.EdgeRuleEventDetected, state.EdgeRuleEventWarned, state.EdgeRuleEventBlocked} {
		q.Outcome = outcome
		events, err := list(ctx, q)
		if err != nil {
			return nil, false, fmt.Errorf("edgerules: read %s detections: %w", outcome, err)
		}
		if len(events) > api.EdgeWAFReviewMaxEvents {
			events, truncated = events[:api.EdgeWAFReviewMaxEvents], true
		}
		all = append(all, events...)
	}
	return all, truncated, nil
}

// reviewEmergencyRuleIDs is the emergency rule event ids a review reads
// apart from the app's own: the current set's, the app's excluded ones and,
// where the store can list the app's rules with events, every emergency
// rule among them (retired rules included), so none is read as the app's.
func reviewEmergencyRuleIDs(ctx context.Context, store state.EdgeRuleEventStore, q state.EdgeRuleEventQuery, current, excluded []string) ([]string, error) {
	ids := slices.Clone(current)
	add := func(id string) {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, id := range excluded {
		add(id)
	}
	lister, ok := store.(state.EdgeRuleEventRuleLister)
	if !ok || q.AppID == "" {
		return ids, nil
	}
	seen, err := lister.ListEdgeRuleEventRuleIDs(ctx, q.AppID, q.Since)
	if err != nil {
		return nil, fmt.Errorf("edgerules: list rules with detections: %w", err)
	}
	for _, id := range seen {
		if _, emergency := api.EdgeWAFEmergencyRuleIDForUUID(id); emergency {
			add(id)
		}
	}
	return ids, nil
}

// wafReviewEventsOwnFirst reads a review's detections. A query that names
// a rule, or an app with no emergency rule, reads them in one pass;
// otherwise every rule but the emergency rules is read first and the
// emergency rules after, under one bound (wafReviewEventsInOrder). Either
// way it is at most two queries per outcome.
func wafReviewEventsOwnFirst(ctx context.Context, store state.EdgeRuleEventStore, q state.EdgeRuleEventQuery, emergencyRuleIDs []string) ([]state.EdgeRuleEvent, bool, error) {
	if q.RuleID != "" || len(emergencyRuleIDs) == 0 {
		return wafReviewEvents(ctx, store, q)
	}
	own, emergency := q, q
	own.ExcludeRuleIDs, emergency.RuleIDs = emergencyRuleIDs, emergencyRuleIDs
	return wafReviewEventsInOrder(ctx, store, []state.EdgeRuleEventQuery{own, emergency})
}

// wafReviewEventsInOrder runs each query's review read in order, under one
// bound for them all: what one review reads (EdgeWAFReviewMaxEvents per
// outcome). Earlier queries keep their events when the bound is reached;
// a later query is then only probed for one event, and the read says it
// was truncated only if something was left out.
func wafReviewEventsInOrder(ctx context.Context, store state.EdgeRuleEventStore, queries []state.EdgeRuleEventQuery) ([]state.EdgeRuleEvent, bool, error) {
	bound := 3 * api.EdgeWAFReviewMaxEvents
	var all []state.EdgeRuleEvent
	truncated := false
	for i, q := range queries {
		events, cut, err := wafReviewEvents(ctx, store, q)
		if err != nil {
			return nil, false, err
		}
		truncated = truncated || cut
		if room := bound - len(all); len(events) > room {
			events, truncated = events[:room], true
		}
		all = append(all, events...)
		if len(all) >= bound {
			if !truncated {
				left, err := wafReviewEventsLeft(ctx, store, queries[i+1:])
				if err != nil {
					return nil, false, err
				}
				truncated = left
			}
			return all, truncated, nil
		}
	}
	return all, truncated, nil
}

// wafReviewEventsLeft reports whether any of queries has an event.
func wafReviewEventsLeft(ctx context.Context, store state.EdgeRuleEventStore, queries []state.EdgeRuleEventQuery) (bool, error) {
	for _, q := range queries {
		for _, outcome := range []string{state.EdgeRuleEventDetected, state.EdgeRuleEventWarned, state.EdgeRuleEventBlocked} {
			q.Outcome, q.Limit = outcome, 1
			events, err := store.ListEdgeRuleEvents(ctx, q)
			if err != nil {
				return false, fmt.Errorf("edgerules: read %s detections: %w", outcome, err)
			}
			if len(events) > 0 {
				return true, nil
			}
		}
	}
	return false, nil
}

type wafReviewKey struct {
	rule  string
	crs   int
	path  string
	field string
}

type wafReviewAcc struct {
	group    api.EdgeWAFReviewGroup
	clients  map[string]int
	networks map[string]bool
	outside  map[string]bool
	shell    map[string]bool
	scanner  int
}

// WAFReview groups detections by edge rule, CRS rule, review path and field,
// assesses each group and keeps the EdgeWAFReviewMaxGroups largest. It
// sorts events newest first, in place.
func WAFReview(since time.Time, events []state.EdgeRuleEvent, rules []state.EdgeRule, truncated bool) api.EdgeWAFReviewResponse {
	out := wafReviewAllGroups(since, events, rules, truncated)
	if len(out.Groups) > api.EdgeWAFReviewMaxGroups {
		out.Groups = out.Groups[:api.EdgeWAFReviewMaxGroups]
	}
	return out
}

// wafReviewAllGroups is WAFReview without the cap on groups: what a
// decision that must see every group (the block offer) reads.
func wafReviewAllGroups(since time.Time, events []state.EdgeRuleEvent, rules []state.EdgeRule, truncated bool) api.EdgeWAFReviewResponse {
	slices.SortFunc(events, func(a, b state.EdgeRuleEvent) int {
		return cmp.Or(b.OccurredAt.Compare(a.OccurredAt), cmp.Compare(b.ID, a.ID))
	})
	byID := make(map[string]state.EdgeRule, len(rules))
	for _, rule := range rules {
		byID[rule.ID] = rule
	}
	breadth := clientPathBreadth(events)
	kinds := clientContentKinds(events)
	groups := map[wafReviewKey]*wafReviewAcc{}
	for _, e := range events {
		path, field := api.EdgeWAFReviewPath(e.Path), eventField(e)
		scanner := e.ClientIP != "" && breadth[e.ClientIP] >= api.EdgeWAFReviewScannerPaths
		for _, crs := range slices.Compact(slices.Sorted(slices.Values(e.WAFRuleIDs))) {
			k := wafReviewKey{rule: e.RuleID, crs: crs, path: path, field: field}
			acc := groups[k]
			if acc == nil {
				acc = newWAFReviewAcc(k, eventRule(byID, e.RuleID))
				groups[k] = acc
			}
			acc.add(e, scanner, kinds[e.ClientIP])
		}
	}
	out := api.EdgeWAFReviewResponse{Since: since, Scanned: len(events), Truncated: truncated, Groups: make([]api.EdgeWAFReviewGroup, 0, len(groups))}
	for _, acc := range groups {
		out.Groups = append(out.Groups, acc.finish())
	}
	slices.SortFunc(out.Groups, func(a, b api.EdgeWAFReviewGroup) int {
		return cmp.Or(cmp.Compare(b.Events, a.Events), strings.Compare(a.RuleID, b.RuleID),
			cmp.Compare(a.CRSRuleID, b.CRSRuleID), strings.Compare(a.Path, b.Path), strings.Compare(a.Field, b.Field))
	})
	return out
}

// eventField is the one request field a detection matched, or "" when it
// matched several or none is named: a detection lists where all its CRS
// rules matched, so with two fields it does not say which rule matched
// which.
func eventField(e state.EdgeRuleEvent) string {
	field := ""
	for _, loc := range e.WAFLocations {
		f, ok := api.EdgeWAFExclusionField(loc)
		if !ok || (field != "" && f != field) {
			return ""
		}
		field = f
	}
	return field
}

// suggestedExclusion limits a group's exclusion to its field and path, or
// nil when either is not known.
func suggestedExclusion(k wafReviewKey) *api.EdgeWAFFieldExclusion {
	if k.field == "" {
		return nil
	}
	path, ok := api.EdgeWAFExclusionPath(k.path)
	if !ok {
		return nil
	}
	return &api.EdgeWAFFieldExclusion{RuleID: k.crs, Field: k.field, Path: path}
}

// clientPathBreadth counts the distinct review paths each client was
// flagged on by a CRS rule. Oversized detections (uninspected headers or
// URI, ADR-831 amendments 20 and 21) carry no CRS rule and do not count: a
// client that sends long queries to many paths is not scanning.
func clientPathBreadth(events []state.EdgeRuleEvent) map[string]int {
	paths := map[string]map[string]bool{}
	for _, e := range events {
		if e.ClientIP == "" || len(e.WAFRuleIDs) == 0 {
			continue
		}
		if paths[e.ClientIP] == nil {
			paths[e.ClientIP] = map[string]bool{}
		}
		paths[e.ClientIP][api.EdgeWAFReviewPath(e.Path)] = true
	}
	out := make(map[string]int, len(paths))
	for ip, set := range paths {
		out[ip] = len(set)
	}
	return out
}

// contentKind is a set of kinds of legitimate content.
type contentKind uint8

const (
	contentGraphQL contentKind = 1 << iota
	contentSQL
	contentHTML
	contentShell
)

// clientContentKinds reads, for each client, the kinds of legitimate
// content that explain every CRS rule it tripped in the window. None marks
// a client that did what real users do not (ADR-831 amendment 25): it
// tripped a rule outside the false-positive catalog, or rules no one kind
// explains. Real users send one kind of legitimate content; an attacker
// probing an endpoint usually trips other rules, or mixes SQL injection
// (942100) with XSS (941160), both in the catalog.
func clientContentKinds(events []state.EdgeRuleEvent) map[string]contentKind {
	out := map[string]contentKind{}
	for _, e := range events {
		if e.ClientIP == "" {
			continue
		}
		for _, crs := range e.WAFRuleIDs {
			kinds := falsePositiveKinds(crs)
			if seen, ok := out[e.ClientIP]; ok {
				kinds &= seen
			}
			out[e.ClientIP] = kinds
		}
	}
	return out
}

// falsePositiveKinds are the kinds of legitimate content a catalog CRS rule
// flags, or none for a rule outside the catalog. One GraphQL client trips
// 942190 in URLs and 932235 and 942290 in bodies; that is one kind. 932235
// also flags shell commands, so the client's other rules tell which it is.
func falsePositiveKinds(crs int) contentKind {
	switch {
	case api.EdgeWAFKnownFalsePositive(crs) == "":
		return 0
	case crs == 932235:
		return contentGraphQL | contentShell
	case crs == 942190 || crs == 942290:
		return contentGraphQL
	case crs == 941160:
		return contentHTML
	case api.EdgeWAFRuleCategory(crs) == "rce":
		return contentShell
	}
	return contentSQL
}

// reviewNetwork is the /24 (IPv6 /48) a client address belongs to, or the
// address itself when it does not parse.
func reviewNetwork(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	bits := 48
	if addr.Unmap().Is4() {
		addr, bits = addr.Unmap(), 24
	}
	if p, err := addr.Prefix(bits); err == nil {
		return p.String()
	}
	return ip
}

func newWAFReviewAcc(k wafReviewKey, rule state.EdgeRule) *wafReviewAcc {
	g := api.EdgeWAFReviewGroup{
		RuleID: k.rule, RuleName: rule.Name, CRSRuleID: k.crs, Path: k.path,
		Category: api.EdgeWAFRuleCategory(k.crs), KnownFalsePositive: api.EdgeWAFKnownFalsePositive(k.crs),
		Field: k.field, SuggestedExclusion: suggestedExclusion(k),
		RequestIDs: []string{},
	}
	if _, ok := api.EdgeWAFEmergencyRuleIDForUUID(k.rule); ok {
		// An emergency rule has no CRS exclusion to suggest.
		g.Category, g.KnownFalsePositive, g.SuggestedExclusion = api.EdgeWAFEmergencyCategory, "", nil
	}
	if waf := rule.Action.WAF; waf != nil {
		g.RuleMode = waf.Mode
		g.Excluded = slices.Contains(waf.ExcludeRuleIDs, k.crs) || (g.SuggestedExclusion != nil &&
			slices.ContainsFunc(waf.ExcludeFields, func(x api.EdgeWAFFieldExclusion) bool { return x.Covers(*g.SuggestedExclusion) }))
	}
	return &wafReviewAcc{group: g, clients: map[string]int{}, networks: map[string]bool{}, outside: map[string]bool{}, shell: map[string]bool{}}
}

// add counts one detection; events arrive newest first.
func (a *wafReviewAcc) add(e state.EdgeRuleEvent, scanner bool, kinds contentKind) {
	g := &a.group
	g.Events++
	switch e.Outcome {
	case state.EdgeRuleEventWarned:
		g.Warned++
	case state.EdgeRuleEventBlocked:
		g.Blocked++
	default:
		g.Detected++
	}
	if g.LastSeen.IsZero() {
		g.LastSeen = e.OccurredAt
	}
	g.FirstSeen = e.OccurredAt
	if e.RequestID != "" && len(g.RequestIDs) < api.EdgeWAFReviewExamples {
		g.RequestIDs = append(g.RequestIDs, e.RequestID)
	}
	if e.ClientIP != "" {
		a.clients[e.ClientIP]++
		a.networks[reviewNetwork(e.ClientIP)] = true
		switch kinds {
		case 0:
			a.outside[e.ClientIP] = true
		case contentShell:
			a.shell[e.ClientIP] = true
		}
	}
	if scanner {
		a.scanner++
	}
}

func (a *wafReviewAcc) finish() api.EdgeWAFReviewGroup {
	g := a.group
	g.Clients = len(a.clients)
	g.Networks = len(a.networks)
	g.OtherSignatureClients = len(a.outside)
	top := 0
	for _, n := range a.clients {
		top = max(top, n)
	}
	g.TopClientPercent = top * 100 / g.Events
	g.ScannerPercent = a.scanner * 100 / g.Events
	g.Assessment, g.Reason = assessWAFReviewGroup(g, len(a.shell))
	return g
}

// assessWAFReviewGroup labels a group. Scanning beats the catalog: a
// scanner that trips a rule legitimate traffic also trips is still an
// attack. Only the catalog makes a likely false positive: spread across
// clients is what a false positive looks like, but a few addresses probing
// one endpoint look the same, and the review must not steer a customer into
// excluding a signature an attacker is hitting (ADR-831 amendment 21). A
// spread group stays for review, and its reason says it is spread.
func assessWAFReviewGroup(g api.EdgeWAFReviewGroup, shellClients int) (string, string) {
	if id, ok := api.EdgeWAFEmergencyRuleIDForUUID(g.RuleID); ok {
		return assessWAFEmergencyGroup(g, id)
	}
	switch {
	case g.Excluded:
		return api.EdgeWAFReviewExcluded, fmt.Sprintf("the rule excludes CRS %d now; these detections came before the exclusion", g.CRSRuleID)
	case g.ScannerPercent >= 50:
		return api.EdgeWAFReviewLikelyAttack, fmt.Sprintf("%d%% of these detections came from clients flagged on %d or more paths, as scanners are",
			g.ScannerPercent, api.EdgeWAFReviewScannerPaths)
	case g.KnownFalsePositive != "":
		if missing := falsePositiveEvidenceMissing(g, shellClients); missing != "" {
			return api.EdgeWAFReviewUndecided, fmt.Sprintf("CRS %d is a documented false positive (%s), but %s; "+
				"an attacker probing one endpoint looks the same, so open the example requests, then exclude it with %s if they are legitimate",
				g.CRSRuleID, g.KnownFalsePositive, missing, "`"+g.ExcludeCommand()+"`")
		}
		return api.EdgeWAFReviewLikelyFalsePositive, fmt.Sprintf("a documented false positive (%s), from %d clients on %d networks over %s",
			g.KnownFalsePositive, g.Clients, g.Networks, g.LastSeen.Sub(g.FirstSeen).Truncate(time.Minute))
	case g.Clients >= api.EdgeWAFReviewMinClients && g.TopClientPercent <= 50:
		return api.EdgeWAFReviewUndecided, fmt.Sprintf("%d clients were flagged on this path and none sent most of the detections, "+
			"as with a false positive, but a few addresses probing one endpoint look the same; "+
			"open the example requests, then exclude it with %s if they are legitimate", g.Clients, "`"+g.ExcludeCommand()+"`")
	}
	return api.EdgeWAFReviewUndecided, "too few clients to tell; open the example requests"
}

// assessWAFEmergencyGroup labels a group of WAF emergency rule matches
// (ADR-20261202210153). The rule is not the app's and its "CRS rule" is the
// emergency rule's SecLang id, so the way out is excluding the emergency
// rule for the app, never a CRS exclusion. An emergency rule targets one
// published exploit, so the review never calls its matches a likely false
// positive.
func assessWAFEmergencyGroup(g api.EdgeWAFReviewGroup, id string) (string, string) {
	switch {
	case g.Excluded:
		return api.EdgeWAFReviewExcluded, fmt.Sprintf("this app excludes %s now; these matches came before the exclusion", api.EdgeWAFEmergencyRuleLabel(id))
	case g.ScannerPercent >= 50:
		return api.EdgeWAFReviewLikelyAttack, fmt.Sprintf("%d%% of these matches came from clients flagged on %d or more paths, as scanners are",
			g.ScannerPercent, api.EdgeWAFReviewScannerPaths)
	}
	return api.EdgeWAFReviewUndecided, fmt.Sprintf("%s targets a published exploit, so its matches are usually attacks; "+
		"open the example requests, then turn it off for this app with `gregale edge rule emergency disable %s --app <app>` if they are legitimate",
		api.EdgeWAFEmergencyRuleLabel(id), id)
}

// falsePositiveEvidenceMissing says what a documented false positive lacks
// before the review calls it likely and offers to exclude it, or "" (ADR-831
// amendment 25). The catalog says which signatures real traffic trips; it
// cannot say that this traffic is real. That takes clients spread over
// networks and time, none of them dominant, most of them tripping nothing
// outside the catalog. Shell commands also need one body or query field on
// one path (amendments 29 and 30): text that shows them and a command
// injection trip the same rules, and an exclusion for the whole WAF rule
// would turn off most command-injection detection. Real text is not in a
// header or cookie; Shellshock probes are.
func falsePositiveEvidenceMissing(g api.EdgeWAFReviewGroup, shellClients int) string {
	switch {
	case g.Clients < api.EdgeWAFReviewMinClients:
		return fmt.Sprintf("only %d client(s) sent it", g.Clients)
	case g.Networks < api.EdgeWAFReviewMinNetworks:
		return fmt.Sprintf("its %d clients are on only %d network(s)", g.Clients, g.Networks)
	case g.TopClientPercent > 50:
		return fmt.Sprintf("one client sent %d%% of it", g.TopClientPercent)
	case g.LastSeen.Sub(g.FirstSeen) < api.EdgeWAFReviewMinSpan:
		return fmt.Sprintf("it all arrived within %s, under %s", g.LastSeen.Sub(g.FirstSeen).Truncate(time.Minute), api.EdgeWAFReviewMinSpan)
	case g.OtherSignatureClients*2 >= g.Clients:
		return fmt.Sprintf("%d of its %d clients also tripped signatures outside the catalog or of another kind", g.OtherSignatureClients, g.Clients)
	case shellClients*2 >= g.Clients && (g.SuggestedExclusion == nil || !strings.HasPrefix(g.Field, "ARGS:")):
		return fmt.Sprintf("%d of its %d clients sent shell commands, which trip the same rules in text and in a command injection, and not in one known body or query field", shellClients, g.Clients)
	}
	return ""
}

// POST /v1/edge-rules/{id}/waf-exclusions
func (s *Service) UpdateEdgeWAFExclusions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	row, prob := s.ruleForUpdate(r.Context(), acct, r.PathValue("id"))
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var req api.EdgeWAFExclusionsRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	update, prob := WAFExclusionsUpdate(row, req)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	m, prob := s.updateRule(r.Context(), acct, row, update, func(ctx context.Context) (string, *api.Problem) {
		return s.ifMatchProblem(ctx, r, row.AppID)
	})
	s.writeRuleMutation(r.Context(), w, acct, m, prob, http.StatusOK)
}

// UpdateWAFExclusions applies req to one of the account's kind=waf rules
// through the same path as PATCH, without an If-Match precondition (the
// dashboard's exclude button).
func (s *Service) UpdateWAFExclusions(ctx context.Context, acct state.Account, ruleID string, req api.EdgeWAFExclusionsRequest) (api.EdgeRuleResponse, *api.Problem) {
	row, prob := s.ruleForUpdate(ctx, acct, ruleID)
	if prob != nil {
		return api.EdgeRuleResponse{}, prob
	}
	update, prob := WAFExclusionsUpdate(row, req)
	if prob != nil {
		return api.EdgeRuleResponse{}, prob
	}
	m, prob := s.updateRule(ctx, acct, row, update, nil)
	if prob != nil {
		return api.EdgeRuleResponse{}, prob
	}
	return s.RuleResponse(acct, m.row), nil
}

// appendFieldExclusions applies req's field exclusions to cur.
func appendFieldExclusions(cur []api.EdgeWAFFieldExclusion, req api.EdgeWAFExclusionsRequest) []api.EdgeWAFFieldExclusion {
	return slices.DeleteFunc(slices.Concat(cur, req.AddFields), func(x api.EdgeWAFFieldExclusion) bool {
		return slices.Contains(req.RemoveFields, x)
	})
}

// WAFExclusionsUpdate is the update that applies req to a kind=waf rule's
// exclude_rule_ids and exclude_fields, keeping the rest of its action (the penalty is kept by
// the update path).
func WAFExclusionsUpdate(row state.EdgeRule, req api.EdgeWAFExclusionsRequest) (api.UpdateEdgeRuleRequest, *api.Problem) {
	cur := row.Action.WAF
	if row.Kind != state.EdgeRuleKindWAF || cur == nil {
		return api.UpdateEdgeRuleRequest{}, api.ErrValidation("waf exclusions apply to kind=waf rules only")
	}
	if prob := req.Validate(); prob != nil {
		return api.UpdateEdgeRuleRequest{}, prob
	}
	a := api.EdgeRuleWAFAction{ExcludeFields: appendFieldExclusions(cur.ExcludeFields, req), Mode: cur.Mode, ParanoiaLevel: cur.ParanoiaLevel, AnomalyThreshold: cur.AnomalyThreshold, InspectBodyBytes: cur.InspectBodyBytes,
		GraphQLPaths: slices.Clone(cur.GraphQLPaths)}
	for _, id := range slices.Concat(cur.ExcludeRuleIDs, req.Add) {
		if !slices.Contains(req.Remove, id) {
			a.ExcludeRuleIDs = append(a.ExcludeRuleIDs, id)
		}
	}
	if prob := a.Validate(); prob != nil {
		return api.UpdateEdgeRuleRequest{}, prob
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return api.UpdateEdgeRuleRequest{}, api.ErrCapacity("could not encode the waf action")
	}
	action := json.RawMessage(raw)
	return api.UpdateEdgeRuleRequest{Action: &action}, nil
}
