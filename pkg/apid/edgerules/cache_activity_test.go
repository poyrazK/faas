package edgerules

import (
	"math"
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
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
