package edgerules

// Operator WAF emergency rule report (ADR-20261202210153 amendment 2): what
// each emergency rule matched across the fleet, by action and app, a hint
// per app from its sampled events, and how the in-path check fared. It
// reads gatewayd-internal's gateway_waf_emergency_* series, which count
// every match, and edge_rule_events, which keep a sample.

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

// Report sources, as for the gateway traffic report.
const (
	EmergencyStatsObserved      = "observed"
	EmergencyStatsPartial       = "partial"
	EmergencyStatsUnavailable   = "unavailable"
	EmergencyStatsNotConfigured = "not_configured"
)

// Query names.
const (
	qEmergencyRuleAction = "matches_by_rule_action"
	qEmergencyRuleApp    = "matches_by_rule_app"
	qEmergencyRuleApps   = "apps_by_rule"
	qEmergencyChecks     = "checks_by_outcome"
	qEmergencySkips      = "skips_by_reason"
	qEmergencyP95        = "check_p95"
)

// emergencyStatsMaxSeries bounds the rule × app series read: 50 rules × the
// apps each lists, with room for retired rules.
const emergencyStatsMaxSeries = 1000

// EmergencyStatsQueries is the report's PromQL for a window, by name.
func EmergencyStatsQueries(window time.Duration) map[string]string {
	w := fmt.Sprintf("%ds", int(window.Seconds()))
	inc := func(series string) string { return promql.CounterIncrease(series, w) }
	byRuleApp := fmt.Sprintf(`sum by (rule, app) (%s) > 0`, inc("gateway_waf_emergency_matches_total"))
	return map[string]string{
		qEmergencyRuleAction: fmt.Sprintf(`sum by (rule, action) (%s) > 0`, inc("gateway_waf_emergency_matches_total")),
		qEmergencyRuleApp:    fmt.Sprintf(`topk(%d, %s)`, emergencyStatsMaxSeries, byRuleApp),
		qEmergencyRuleApps:   fmt.Sprintf(`count by (rule) (%s)`, byRuleApp),
		qEmergencyChecks:     fmt.Sprintf(`sum by (outcome) (%s)`, inc("gateway_waf_emergency_checks_total")),
		qEmergencySkips:      fmt.Sprintf(`sum by (reason) (%s) > 0`, inc("gateway_waf_emergency_skips_total")),
		qEmergencyP95:        fmt.Sprintf(`histogram_quantile(0.95, sum by (le) (%s))`, inc("gateway_waf_emergency_check_seconds_bucket")),
	}
}

// EmergencyStatsQuerier is the Prometheus client the report needs.
type EmergencyStatsQuerier interface {
	QueryVectorAt(ctx context.Context, query string, at time.Time) ([]promql.VectorSample, error)
}

// EmergencyStatsSamples is what ReadEmergencyStats returned.
type EmergencyStatsSamples struct {
	ByQuery map[string][]promql.VectorSample
	Failed  []string
	Source  string
}

// ReadEmergencyStats runs the report's queries concurrently, evaluated at at
// under api.ObsWAFEmergencyPrometheusBudget. A missing client is
// not_configured; every query failing is unavailable; some, partial.
func ReadEmergencyStats(ctx context.Context, client *promql.Client, window time.Duration, at time.Time) EmergencyStatsSamples {
	if client == nil || client.BaseURL() == "" {
		return EmergencyStatsSamples{Source: EmergencyStatsNotConfigured, ByQuery: map[string][]promql.VectorSample{}}
	}
	return readEmergencyStats(ctx, client.WithTimeout(api.ObsWAFEmergencyPrometheusBudget), window, at)
}

func readEmergencyStats(ctx context.Context, q EmergencyStatsQuerier, window time.Duration, at time.Time) EmergencyStatsSamples {
	ctx, cancel := context.WithTimeout(ctx, api.ObsWAFEmergencyPrometheusBudget)
	defer cancel()
	queries := EmergencyStatsQueries(window)
	out := EmergencyStatsSamples{ByQuery: make(map[string][]promql.VectorSample, len(queries))}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, query := range queries {
		wg.Go(func() {
			rows, err := q.QueryVectorAt(ctx, query, at)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				out.Failed = append(out.Failed, name)
				return
			}
			out.ByQuery[name] = rows
		})
	}
	wg.Wait()
	sort.Strings(out.Failed)
	switch {
	case len(out.Failed) == 0:
		out.Source = EmergencyStatsObserved
	case len(out.Failed) == len(queries):
		out.Source = EmergencyStatsUnavailable
	default:
		out.Source = EmergencyStatsPartial
	}
	return out
}

// EmergencyStatsInput is everything the report is built from. The funcs may
// be nil; a nil or failing one leaves what it would have filled empty.
type EmergencyStatsInput struct {
	Now     time.Time
	Window  time.Duration
	Samples EmergencyStatsSamples
	// Set and Version are the stored rule set.
	Set     api.EdgeWAFEmergencyRuleSet
	Version int64
	// Lookup resolves an app ID to its slug and account.
	Lookup func(appID string) (slug, accountID string, ok bool)
	// Excluded reports whether the app excludes the GM rule now.
	Excluded func(appID, rule string) bool
	// Events is the app's sampled events of the rule (by its event UUID)
	// since the window began, newest first, at most
	// api.ObsWAFEmergencyEventsPerApp.
	Events func(appID, ruleUUID string, since time.Time) []state.EdgeRuleEvent
}

// BuildEmergencyStats builds the report.
func BuildEmergencyStats(in EmergencyStatsInput) api.ObsWAFEmergencyResponse {
	out := api.ObsWAFEmergencyResponse{
		GeneratedAt: in.Now, Window: in.Window.String(), Source: in.Samples.Source, Failed: in.Samples.Failed,
		Version: in.Version, Checks: emergencyChecks(in.Samples.ByQuery),
	}
	out.Rules = make([]api.ObsWAFEmergencyRuleStat, 0, len(in.Set.Rules))
	stored := map[string]bool{}
	for _, r := range in.Set.Rules {
		stored[r.ID] = true
		out.Rules = append(out.Rules, api.ObsWAFEmergencyRuleStat{ID: r.ID, Title: r.Title, Reference: r.Reference, Mode: r.Mode,
			TopApps: []api.ObsWAFEmergencyAppStat{}})
	}
	// A rule no longer in the set that still matched in the window is
	// listed after the stored ones, in id order.
	var retired []string
	for _, name := range []string{qEmergencyRuleAction, qEmergencyRuleApp} {
		for _, s := range in.Samples.ByQuery[name] {
			if id := s.Labels["rule"]; validEmergencyID(id) && !stored[id] && !slices.Contains(retired, id) {
				retired = append(retired, id)
			}
		}
	}
	slices.Sort(retired)
	for _, id := range retired {
		out.Rules = append(out.Rules, api.ObsWAFEmergencyRuleStat{ID: id, Mode: "retired", TopApps: []api.ObsWAFEmergencyAppStat{}})
	}
	byID := make(map[string]*api.ObsWAFEmergencyRuleStat, len(out.Rules))
	for i := range out.Rules {
		byID[out.Rules[i].ID] = &out.Rules[i]
	}
	for _, s := range in.Samples.ByQuery[qEmergencyRuleAction] {
		r, ok := byID[s.Labels["rule"]]
		if !ok {
			continue
		}
		switch s.Labels["action"] {
		case "blocked":
			r.Blocked += count(s.Value)
		default:
			r.Observed += count(s.Value)
		}
	}
	for _, s := range in.Samples.ByQuery[qEmergencyRuleApps] {
		if r, ok := byID[s.Labels["rule"]]; ok {
			r.Apps = int(count(s.Value))
		}
	}
	apps := map[string][]promql.VectorSample{}
	for _, s := range in.Samples.ByQuery[qEmergencyRuleApp] {
		apps[s.Labels["rule"]] = append(apps[s.Labels["rule"]], s)
	}
	since := in.Now.Add(-in.Window)
	for id, rows := range apps {
		r, ok := byID[id]
		if !ok {
			continue
		}
		slices.SortFunc(rows, func(a, b promql.VectorSample) int {
			if c := cmp.Compare(b.Value, a.Value); c != 0 {
				return c
			}
			return strings.Compare(a.Labels["app"], b.Labels["app"])
		})
		for _, s := range rows[:min(len(rows), api.ObsWAFEmergencyAppsPerRule)] {
			r.TopApps = append(r.TopApps, emergencyAppStat(in, id, s.Labels["app"], count(s.Value), since))
		}
		if r.Apps < len(rows) {
			r.Apps = len(rows)
		}
	}
	return out
}

func emergencyAppStat(in EmergencyStatsInput, rule, appID string, matches int64, since time.Time) api.ObsWAFEmergencyAppStat {
	a := api.ObsWAFEmergencyAppStat{AppID: appID, Matches: matches}
	if in.Lookup != nil {
		if slug, account, ok := in.Lookup(appID); ok {
			a.Slug, a.AccountID = slug, account
		}
	}
	if in.Excluded != nil {
		a.Excluded = in.Excluded(appID, rule)
	}
	var events []state.EdgeRuleEvent
	if in.Events != nil {
		events = in.Events(appID, api.EdgeWAFEmergencyRuleUUID(rule), since)
	}
	emergencyHint(&a, events)
	return a
}

// emergencyHint judges one app's matches of one rule from their sampled
// events. A rule aims at one published exploit, so matches from scanners
// are an attack; matches that look like the app's own traffic (as the WAF
// review requires of a likely false positive, ADR-831 amendment 25: enough
// clients on enough networks, none dominant, over hours, few scanners)
// suggest the rule also matches something legitimate.
func emergencyHint(a *api.ObsWAFEmergencyAppStat, events []state.EdgeRuleEvent) {
	a.Sampled = len(events)
	if len(events) == 0 {
		a.Hint, a.HintReason = api.EdgeWAFEmergencyHintNoEvents, "no sampled event in the window"
		return
	}
	byClient := map[string]int{}
	networks := map[string]bool{}
	paths := map[string]map[string]bool{}
	first, last := events[0].OccurredAt, events[0].OccurredAt
	for _, e := range events {
		ip := e.ClientIP
		if ip == "" {
			ip = "-"
		}
		byClient[ip]++
		networks[reviewNetwork(ip)] = true
		if paths[ip] == nil {
			paths[ip] = map[string]bool{}
		}
		paths[ip][api.EdgeWAFReviewPath(e.Path)] = true
		if e.OccurredAt.Before(first) {
			first = e.OccurredAt
		}
		if e.OccurredAt.After(last) {
			last = e.OccurredAt
		}
	}
	top, scanned := 0, 0
	for ip, n := range byClient {
		top = max(top, n)
		if len(paths[ip]) >= api.EdgeWAFReviewScannerPaths {
			scanned += n
		}
	}
	a.Clients, a.Networks = len(byClient), len(networks)
	a.TopClientPercent = percentOf(top, len(events))
	a.ScannerPercent = percentOf(scanned, len(events))
	span := last.Sub(first)
	switch {
	case a.ScannerPercent >= 50:
		a.Hint, a.HintReason = api.EdgeWAFEmergencyHintLikelyAttack,
			fmt.Sprintf("%d%% of sampled matches came from clients that hit %d or more paths, as scanners do", a.ScannerPercent, api.EdgeWAFReviewScannerPaths)
	case a.Clients >= api.EdgeWAFReviewMinClients && a.Networks >= api.EdgeWAFReviewMinNetworks &&
		a.TopClientPercent <= 50 && span >= api.EdgeWAFReviewMinSpan:
		a.Hint, a.HintReason = api.EdgeWAFEmergencyHintPossibleFalsePositive,
			fmt.Sprintf("%d clients on %d networks over %s, none above %d%%, few scanners: open the examples before blocking",
				a.Clients, a.Networks, span.Truncate(time.Minute), a.TopClientPercent)
	default:
		a.Hint, a.HintReason = api.EdgeWAFEmergencyHintReview,
			fmt.Sprintf("%d clients on %d networks over %s, busiest client %d%%", a.Clients, a.Networks, span.Truncate(time.Minute), a.TopClientPercent)
	}
}

func emergencyChecks(q map[string][]promql.VectorSample) api.ObsWAFEmergencyChecks {
	c := api.ObsWAFEmergencyChecks{SkippedBy: map[string]int64{}}
	for _, s := range q[qEmergencyChecks] {
		switch s.Labels["outcome"] {
		case "clean":
			c.Clean += count(s.Value)
		case "matched":
			c.Matched += count(s.Value)
		case "skipped":
			c.Skipped += count(s.Value)
		case "error":
			c.Errors += count(s.Value)
		case "refused":
			c.Refused += count(s.Value)
		}
	}
	for _, s := range q[qEmergencySkips] {
		if reason := s.Labels["reason"]; reason != "" {
			c.SkippedBy[reason] += count(s.Value)
		}
	}
	if rows := q[qEmergencyP95]; len(rows) == 1 && !math.IsNaN(rows[0].Value) && !math.IsInf(rows[0].Value, 0) {
		c.P95Ms = math.Round(rows[0].Value*1e6) / 1e3
	}
	return c
}

// count rounds an increase() result, which extrapolates, to whole events.
func count(v float64) int64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	return int64(math.Round(v))
}

func validEmergencyID(id string) bool {
	_, ok := api.EdgeWAFEmergencyNumber(id)
	return ok
}

func percentOf(n, total int) int {
	if total == 0 {
		return 0
	}
	return int(math.Round(100 * float64(n) / float64(total)))
}
