package edgerules

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

type refreshImpactHistory struct {
	state.EdgeRuleSetVersionStore
	versions []state.EdgeRuleSetVersion
	head     int
}

func (h refreshImpactHistory) ListEdgeRuleSetVersions(_ context.Context, _ string, _ int) ([]state.EdgeRuleSetVersion, error) {
	return h.versions, nil
}

func (h refreshImpactHistory) GetEdgeRuleSetVersion(_ context.Context, _ string, version int) (state.EdgeRuleSetVersion, error) {
	for _, row := range h.versions {
		if row.Version == version {
			return row, nil
		}
	}
	return state.EdgeRuleSetVersion{}, state.ErrNotFound
}

func (h refreshImpactHistory) LatestEdgeRuleSetVersion(_ context.Context, _ string) (int, error) {
	return h.head, nil
}

func refreshImpactTestHistory() (state.EdgeRule, refreshImpactHistory, time.Time) {
	switchAt := time.Date(2026, 12, 1, 13, 15, 0, 0, time.UTC)
	before := state.EdgeRule{
		ID: "pricing", AppID: "shop", AccountID: "acct", Kind: state.EdgeRuleKindCache, Enabled: true,
		MatchHost: "@app", MatchPath: "/api/pricing", MatchMethods: []string{"GET"},
		Action: state.EdgeRuleAction{Cache: &state.EdgeRuleCacheAction{
			MaxAgeSeconds: 60, StaleWhileRevalidateSeconds: 30, StaleIfErrorSeconds: 15,
		}},
	}
	after := before
	after.Action.Cache = &state.EdgeRuleCacheAction{
		MaxAgeSeconds: 60, StaleWhileRevalidateSeconds: 90, RefreshOnlyWhenAwake: true,
	}
	renamed := after
	renamed.Name = "Pricing cache"
	return renamed, refreshImpactHistory{
		head: 4,
		versions: []state.EdgeRuleSetVersion{
			{AppID: before.AppID, Version: 4, CreatedAt: switchAt.Add(3 * time.Hour), RuleCount: 1, Rules: []state.EdgeRule{renamed}},
			{AppID: before.AppID, Version: 3, CreatedAt: switchAt, RuleCount: 1, Rules: []state.EdgeRule{after}},
			{AppID: before.AppID, Version: 2, CreatedAt: switchAt.Add(-2 * time.Hour), RuleCount: 1, Rules: []state.EdgeRule{before}},
			{AppID: before.AppID, Version: 1, CreatedAt: switchAt.Add(-26 * time.Hour), RuleCount: 1, Rules: []state.EdgeRule{before}},
		},
	}, switchAt
}

func TestCacheRefreshImpactMeasuresSettledRuleWindows(t *testing.T) {
	for _, tc := range []struct {
		name, want            string
		beforeGETs, afterGETs int
		collecting, gap, edit bool
		multipleGateways      bool
		gatewayMissingAfter   bool
	}{
		{name: "ready at 20 percent", want: "ready", beforeGETs: 100, afterGETs: 120},
		{name: "collecting", want: "collecting", collecting: true},
		{name: "higher traffic", want: "traffic_changed", beforeGETs: 100, afterGETs: 121},
		{name: "lower traffic", want: "traffic_changed", beforeGETs: 100, afterGETs: 79},
		{name: "low volume", want: "low_traffic", beforeGETs: 19, afterGETs: 20},
		{name: "missing outcome", want: "unavailable", beforeGETs: 100, afterGETs: 100, gap: true},
		{name: "two complete gateways", want: "ready", beforeGETs: 100, afterGETs: 100, multipleGateways: true},
		{name: "a gateway disappeared for the whole after window", want: "unavailable", beforeGETs: 100, afterGETs: 100, multipleGateways: true, gatewayMissingAfter: true},
		{name: "concurrent edit", want: "unavailable", beforeGETs: 100, afterGETs: 100, edit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule, history, switchAt := refreshImpactTestHistory()
			beforeEnd := switchAt.Truncate(time.Hour)
			afterEnd := beforeEnd.Add(25 * time.Hour)
			now := afterEnd.Add(2 * time.Minute)
			if tc.collecting {
				now = afterEnd.Add(time.Minute)
			}
			if tc.edit {
				history.head++
			}
			reads := 0
			client := promql.NewClient("http://metrics.example", wakeImpactHTTP(func(r *http.Request) (*http.Response, error) {
				query := r.URL.Query()
				if q := query.Get("query"); !strings.Contains(q, `app="shop",rule="pricing"`) ||
					!strings.Contains(q, "count_over_time") || !strings.Contains(q, "== 24") ||
					!strings.Contains(q, `gateway_response_cache_activity_app_last_drop_timestamp_seconds{job="gatewayd-internal",app="shop"}`) ||
					!strings.Contains(q, "unless on()") || strings.Contains(q, "sum by") {
					t.Errorf("unexpected comparison query %s", q)
				}
				until, gets, refresh, request := beforeEnd, tc.beforeGETs, 8, 2
				if reads == 1 {
					until, gets, refresh, request = afterEnd, tc.afterGETs, 0, 6
				}
				reads++
				if query.Get("time") != until.Format(time.RFC3339Nano) {
					t.Errorf("query time = %s, want %s", query.Get("time"), until)
				}
				samples := fmt.Sprintf(`
					{"metric":{"outcome":"eligible_get"},"value":[0,"%d"]},
					{"metric":{"outcome":"route_wake"},"value":[0,"%d"]}`, gets, request)
				if !tc.gap || reads == 1 {
					samples += fmt.Sprintf(`,{"metric":{"outcome":"automatic_refresh_wake"},"value":[0,"%d"]}`, refresh)
				}
				if tc.multipleGateways && (reads == 1 || !tc.gatewayMissingAfter) {
					samples += `,
						{"metric":{"instance":"gateway-b","outcome":"eligible_get"},"value":[0,"0"]},
						{"metric":{"instance":"gateway-b","outcome":"route_wake"},"value":[0,"0"]},
						{"metric":{"instance":"gateway-b","outcome":"automatic_refresh_wake"},"value":[0,"0"]}`
				}
				body := `{"status":"success","data":{"resultType":"vector","result":[` + samples + `]}}`
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			}))
			result := compareCacheRefreshImpact(t.Context(), client, history, rule, now)
			if result.State != tc.want || result.Change == nil || !result.Change.ChangedAt.Equal(switchAt) ||
				result.Change.BeforeOnlyWhenAwake || !result.Change.AfterOnlyWhenAwake {
				t.Fatalf("comparison = %+v", result)
			}
			if tc.collecting {
				if reads != 0 {
					t.Fatal("queried telemetry for a window still collecting")
				}
				return
			}
			if reads != 2 {
				t.Fatalf("read %d windows, want 2", reads)
			}
			if tc.gap || tc.edit || tc.gatewayMissingAfter {
				if result.Before != nil || result.After != nil {
					t.Fatalf("returned an incomplete comparison: %+v", result)
				}
				return
			}
			if result.Before == nil || result.After == nil ||
				!result.Before.From.Equal(beforeEnd.Add(-24*time.Hour)) || !result.After.From.Equal(beforeEnd.Add(time.Hour)) ||
				result.Before.EligibleGETs != int64(tc.beforeGETs) || result.After.EligibleGETs != int64(tc.afterGETs) ||
				result.Before.RefreshWakes != 8 || result.After.RefreshWakes != 0 ||
				result.Before.RequestWakes != 2 || result.After.RequestWakes != 6 {
				t.Fatalf("unexpected wake windows: before %+v, after %+v", result.Before, result.After)
			}
		})
	}
}

func TestCacheRefreshImpactRejectsUnprovenBaselines(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*refreshImpactHistory)
	}{
		{"missing history", func(h *refreshImpactHistory) { h.versions = h.versions[:3] }},
		{"gapped history", func(h *refreshImpactHistory) { h.versions = append(h.versions[:1], h.versions[2:]...) }},
		{"route changed at the switch", func(h *refreshImpactHistory) { h.versions[2].Rules[0].MatchPath = "/api/plans" }},
		{"TTL changed in the baseline", func(h *refreshImpactHistory) {
			h.versions[3].Rules[0].Action.Cache = &state.EdgeRuleCacheAction{MaxAgeSeconds: 125}
		}},
		{"prior rule disabled", func(h *refreshImpactHistory) { h.versions[2].Rules[0].Enabled = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule, history, switchAt := refreshImpactTestHistory()
			tc.mutate(&history)
			result := compareCacheRefreshImpact(t.Context(), nil, history, rule, switchAt.Add(48*time.Hour))
			if result.State != "baseline_unavailable" || result.Change != nil {
				t.Fatalf("comparison = %+v", result)
			}
		})
	}
}

func TestCacheRefreshImpactChecksChangesToCompetingRules(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after string
		priority      int
		changeAfter   bool
		expires       bool
		wantBaseline  bool
	}{
		{name: "a higher priority rule takes different routes", before: "/api/catalog", after: "/api/pricing", priority: 10},
		{name: "equal priority can still compete", before: "/api/catalog", after: "/api/pricing", priority: 50},
		{name: "a change after both measurement windows", before: "/api/catalog", after: "/api/pricing", priority: 10, changeAfter: true, wantBaseline: true},
		{name: "a lower priority rule cannot take traffic", before: "/api/catalog", after: "/api/pricing", priority: 60, wantBaseline: true},
		{name: "an unrelated glob", before: "/pages/*", after: "/beta/*", priority: 10, wantBaseline: true},
		{name: "a competing rule expires during the after window", before: "/api/catalog", after: "/api/catalog", priority: 10, expires: true},
		{name: "stable competing rule", before: "/api/catalog", after: "/api/catalog", priority: 10, wantBaseline: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule, history, switchAt := refreshImpactTestHistory()
			rule.MatchPath, rule.Priority = "/api/*", 50
			if tc.changeAfter {
				history.versions[0].CreatedAt = switchAt.Add(26 * time.Hour)
			}
			for i := range history.versions {
				version := &history.versions[i]
				version.Rules[0].MatchPath, version.Rules[0].Priority = rule.MatchPath, rule.Priority
				competing := version.Rules[0]
				competing.ID, competing.Priority, competing.MatchPath = "specific", tc.priority, tc.before
				if i == 0 || (!tc.changeAfter && i == 1) {
					competing.MatchPath = tc.after
				}
				if tc.expires {
					expiresAt := switchAt.Add(8 * time.Hour)
					competing.ExpiresAt = &expiresAt
				}
				version.Rules = append(version.Rules, competing)
				version.RuleCount++
			}
			change, _, err := recordedCacheRefreshChange(t.Context(), history, rule, switchAt.Add(48*time.Hour))
			if err != nil || (change != nil) != tc.wantBaseline {
				t.Fatalf("recorded change = %+v, err = %v, want usable baseline = %v", change, err, tc.wantBaseline)
			}
		})
	}
}

func TestEdgeRuleStatsScopesCacheRefreshImpact(t *testing.T) {
	store := state.NewMemStore()
	ctx := t.Context()
	account, err := store.CreateAccount(ctx, "cache-refresh-impact@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "shop", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "other", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	createRule := func(appID string) state.EdgeRule {
		t.Helper()
		rule, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{
			AccountID: account.ID, AppID: appID, Enabled: true, Kind: state.EdgeRuleKindCache,
			MatchHost: "@app", MatchPath: "/api/pricing",
			Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindCache, Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return rule
	}
	own, foreign := createRule(app.ID), createRule(other.ID)
	service := Service{Host: suggestionHost{store: store, app: app}}
	check := func(ruleID string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/apps/shop/edge-rules/stats?cache_refresh_impact_rule_id="+ruleID, nil)
		req.SetPathValue("slug", app.Slug)
		service.GetEdgeRuleStats(w, req, account)
		if w.Code != want {
			t.Fatalf("stats = %d %s, want %d", w.Code, w.Body, want)
		}
		return w
	}
	check("invalid", http.StatusBadRequest)
	check(foreign.ID, http.StatusNotFound)
	var out api.EdgeRuleStatsResponse
	if err := json.Unmarshal(check(own.ID, http.StatusOK).Body.Bytes(), &out); err != nil ||
		out.CacheRefreshImpact == nil || out.CacheRefreshImpact.State != "baseline_unavailable" {
		t.Fatalf("stats = %+v, decode %v", out, err)
	}
}

func TestCacheRefreshImpactCountsStartupWake(t *testing.T) {
	query := cacheRefreshImpactQuery("app", "rule", time.Unix(25*3600, 0))
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'up{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '1x1500'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '1x1500'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="rule",instance="node",outcome="eligible_get",cache_activity_generation="before"}'
    values: '0+1x749 stale'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="rule",instance="node",outcome="eligible_get",cache_activity_generation="after"}'
    values: '_x749 0+1x750'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="rule",instance="node",outcome="automatic_refresh_wake",cache_activity_generation="before"}'
    values: '3x749 stale'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="rule",instance="node",outcome="automatic_refresh_wake",cache_activity_generation="after"}'
    values: '_x749 1x750'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="rule",instance="node",cache_activity_generation="before"}'
    values: '10x749 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="rule",instance="node",cache_activity_generation="after"}'
    values: '_x749 45000x750'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="rule",instance="node",outcome="route_wake",cache_activity_generation="before"}'
    values: '0x749 stale'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="rule",instance="node",outcome="route_wake",cache_activity_generation="after"}'
    values: '_x749 0x750'
  promql_expr_test:
  - expr: 'round(sum((%s) and on(outcome) gateway_response_cache_rule_activity_total{app="app",rule="rule",outcome="automatic_refresh_wake"}))'
    eval_time: 25h
    exp_samples:
    - labels: '{}'
      value: 1
`, query)
	testCacheRefreshImpactPromQL(t, fixture)
}

func TestCacheRefreshImpactCountsWakesBeforeFirstHourlyScrape(t *testing.T) {
	query := cacheRefreshImpactQuery("app", "rule", time.Unix(25*3600, 0))
	// Scrapes occur every 15 seconds, offset 5 seconds from the hour.
	// Each wake is reflected in the first scrape after its hour boundary.
	// Start scrapes an hour before the measured window.
	values := func(counter func(step int) int) string {
		const steps = 25 * 60 * 60 / 5
		samples := make([]string, steps+1)
		for step := range samples {
			samples[step] = "_"
			if step%3 == 1 {
				samples[step] = strconv.Itoa(counter(step))
			}
		}
		return strings.Join(samples, " ")
	}
	fixture := fmt.Sprintf(`evaluation_interval: 5s
tests:
- interval: 5s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '%s'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '%s'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",instance="node",outcome="eligible_get"}'
    values: '%s'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",instance="node",outcome="route_wake"}'
    values: '%s'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",instance="node",outcome="automatic_refresh_wake"}'
    values: '%s'
  promql_expr_test:
  - expr: 'round(sum((%s) and on(outcome) gateway_response_cache_rule_activity_total{app="app",rule="rule",outcome="automatic_refresh_wake"}))'
    eval_time: 25h
    exp_samples:
    - labels: '{}'
      value: 23
`, values(func(int) int { return 1 }), values(func(int) int { return 1 }),
		values(func(step int) int { return step }), values(func(int) int { return 0 }),
		values(func(step int) int { return step / (60 * 60 / 5) }), query)
	testCacheRefreshImpactPromQL(t, fixture)
}

func TestCacheRefreshImpactChecksDroppedActivityInEachWindow(t *testing.T) {
	query := func(app string, hour int64) string {
		return "round(sum((" + cacheRefreshImpactQuery(app, "rule", time.Unix(hour*3600, 0)) + `) and on (outcome) gateway_response_cache_rule_activity_total{outcome="eligible_get"}))`
	}
	// Both gateways report scrape health. Only one exports rule counters.
	// The other drops this app's updates before it ever creates a series.
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'up{job="gatewayd-internal",instance="complete"}'
    values: '1x2940'
  - series: 'up{job="gatewayd-internal",instance="limited"}'
    values: '1x2940'
  - series: 'faas_compute_metrics_scrape_coverage:by_job{job="gatewayd-internal"}'
    values: '1x2940'
  - series: 'faas_cache_activity_discovery_gap'
    values: '0x2940'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="complete"}'
    values: '1x2940'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="limited"}'
    values: '1x2940'
  - series: 'gateway_response_cache_activity_app_last_drop_timestamp_seconds{job="gatewayd-internal",instance="limited",app="before"}'
    values: '_x719 43200x2220'
  - series: 'gateway_response_cache_activity_app_last_drop_timestamp_seconds{job="gatewayd-internal",instance="limited",app="after"}'
    values: '_x2219 133200x720'
  - series: 'gateway_response_cache_rule_activity_total{app="before",rule="rule",instance="complete",outcome="eligible_get"}'
    values: '0+1x2940'
  - series: 'gateway_response_cache_rule_activity_total{app="before",rule="rule",instance="complete",outcome="route_wake"}'
    values: '0x2940'
  - series: 'gateway_response_cache_rule_activity_total{app="before",rule="rule",instance="complete",outcome="automatic_refresh_wake"}'
    values: '0x2940'
  - series: 'gateway_response_cache_rule_activity_total{app="after",rule="rule",instance="complete",outcome="eligible_get"}'
    values: '0+1x2940'
  - series: 'gateway_response_cache_rule_activity_total{app="after",rule="rule",instance="complete",outcome="route_wake"}'
    values: '0x2940'
  - series: 'gateway_response_cache_rule_activity_total{app="after",rule="rule",instance="complete",outcome="automatic_refresh_wake"}'
    values: '0x2940'
  promql_expr_test:
  - expr: '%s'
    eval_time: 24h
    exp_samples: []
  - expr: '%s'
    eval_time: 49h
    exp_samples:
    - labels: '{}'
      value: 1440
  - expr: '%s'
    eval_time: 24h
    exp_samples:
    - labels: '{}'
      value: 1440
  - expr: '%s'
    eval_time: 49h
    exp_samples: []
`, query("before", 24), query("before", 49), query("after", 24), query("after", 49))
	testCacheRefreshImpactPromQL(t, fixture)
}

func TestCacheRefreshImpactRequiresCoverageFromDepartedGateway(t *testing.T) {
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'up{job="gatewayd-internal",instance="online"}'
    values: '1x1440'
  - series: 'up{job="gatewayd-internal",instance="offline"}'
    values: '_x400 0x79 stale'
  - series: 'faas_compute_metrics_scrape_coverage:by_job{job="gatewayd-internal"}'
    values: '1x399 0.5x79 1x960'
  - series: 'faas_cache_activity_discovery_gap'
    values: '0x1440'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="online"}'
    values: '1x1440'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",instance="online",outcome="eligible_get"}'
    values: '0+1x1440'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",instance="online",outcome="route_wake"}'
    values: '0x1440'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",instance="online",outcome="automatic_refresh_wake"}'
    values: '0x1440'
  promql_expr_test:
  - expr: '%s'
    eval_time: 24h
    exp_samples: []
`, cacheRefreshImpactQuery("app", "rule", time.Unix(24*3600, 0)))
	testCacheRefreshImpactPromQL(t, fixture)
}

func testCacheRefreshImpactPromQL(t *testing.T, fixture string) {
	t.Helper()
	promtool, err := exec.LookPath("promtool")
	if err != nil {
		t.Skip("promtool is not installed")
	}
	path := filepath.Join(t.TempDir(), "cache-refresh-impact.yml")
	if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), promtool, "test", "rules", path).CombinedOutput(); err != nil {
		t.Fatalf("promtool: %v\n%s", err, out)
	}
}
