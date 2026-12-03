package edgerules

import (
	"io"
	"math"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCacheActivityRowsFiltersToOwnedRulesAndKnownOutcomes(t *testing.T) {
	sample := func(rule, outcome string, value float64) promql.VectorSample {
		return promql.VectorSample{Labels: map[string]string{"rule": rule, "outcome": outcome}, Value: value}
	}
	got := cacheActivityRows([]promql.VectorSample{
		sample("pricing", "edge_response", 90.9),
		sample("pricing", "origin_request", 8.1),
		sample("pricing", "automatic_refresh_wake", 1),
		sample("pricing", "eligible_get", 1000),
		sample("pricing", "route_wake", 4),
		sample("pricing", "route_wake_expired", 1),
		sample("pricing", "route_wake_missing", 1),
		sample("pricing", "route_wake_store_unavailable", 1),
		sample("pricing", "wake_refilled", 3),
		sample("pricing", "wake_refill_skipped", 2),
		sample("pricing", "wake_refill_origin", 4),
		sample("pricing", "wake_refill_used", 2),
		sample("pricing", "bypass_credentials", 3),
		sample("pricing", "bypass_request", 2),
		sample("catalog", "edge_response", 0),
		sample("foreign", "edge_response", 400),
		sample("unknown", "other", 400),
		sample("unknown", "origin_request", math.Inf(1)),
	}, map[string]bool{"pricing": true, "catalog": true, "unknown": true})
	used := int64(2)
	want := []api.EdgeRuleCacheActivityRow{
		{RuleID: "catalog"},
		{
			RuleID: "pricing", EdgeResponses: 91, OriginRequests: 8, RefreshWakes: 1, BypassCredentials: 3, BypassRequest: 2,
			EligibleGETs: 1000, RouteWakes: 4, WakeRefilled: 3, WakeRefillSkipped: 2, WakeRefillOriginRequests: 4, WakeRefillUsed: &used,
			RouteWakeReasons: &api.EdgeRuleCacheWakeReasons{ExpiredCopy: 1, NoUsableCopy: 1, CacheStoreUnavailable: 1, Unknown: 1},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cache activity = %+v, want %+v", got, want)
	}
}

func TestCacheActivityWakeReasonsReconcilePartialAndInconsistentSamples(t *testing.T) {
	sample := func(rule, outcome string, value float64) promql.VectorSample {
		return promql.VectorSample{Labels: map[string]string{"rule": rule, "outcome": outcome}, Value: value}
	}
	rows := cacheActivityRows([]promql.VectorSample{
		sample("old", "route_wake", 7),
		sample("over", "route_wake", 1),
		sample("over", "route_wake_expired", 1),
		sample("over", "route_wake_missing", 1),
		sample("no-total", "route_wake_expired", 1),
	}, map[string]bool{"old": true, "over": true, "no-total": true})
	want := map[string]*api.EdgeRuleCacheWakeReasons{
		"old": {Unknown: 7}, "over": {Unknown: 1}, "no-total": nil,
	}
	if len(rows) != len(want) {
		t.Fatalf("rows = %+v", rows)
	}
	for _, row := range rows {
		if !reflect.DeepEqual(row.RouteWakeReasons, want[row.RuleID]) {
			t.Errorf("rule %s reasons = %+v, want %+v", row.RuleID, row.RouteWakeReasons, want[row.RuleID])
		}
	}
}

type cacheActivityTestHost struct {
	suggestionHost
	client *promql.Client
}

func (h cacheActivityTestHost) PromQL() *promql.Client { return h.client }

func TestCacheActivityAvailabilityReflectsTelemetryCoverage(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "cache-activity-coverage@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "shop", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{
		AccountID: account.ID, AppID: app.ID, Enabled: true, Kind: state.EdgeRuleKindCache,
		MatchHost: "@app", MatchPath: "/pricing",
		Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindCache, Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}},
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name      string
		samples   string
		available bool
	}{
		{name: "gateway coverage missing", samples: `[]`},
		{name: "healthy fleet without activity", samples: `[{"metric":{},"value":[0,"0"]}]`, available: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := promql.NewClient("http://metrics.example", wakeImpactHTTP(func(r *http.Request) (*http.Response, error) {
				want := promql.CacheActivityQuery(app.ID, "1h", now.Add(-time.Hour))
				if got := r.URL.Query().Get("query"); got != want {
					t.Errorf("cache activity query = %q, want %q", got, want)
				}
				body := `{"status":"success","data":{"resultType":"vector","result":` + test.samples + `}}`
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			}))
			service := Service{Host: cacheActivityTestHost{suggestionHost: suggestionHost{store: store, app: app}, client: client}}
			got := service.cacheActivity(ctx, app, "1h", now.Add(-time.Hour), now)
			if got.Available != test.available || len(got.Rules) != 0 {
				t.Fatalf("unexpected cache activity: %+v", got)
			}
		})
	}
}
