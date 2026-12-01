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
		sample("pricing", "refresh_wake", 1),
		sample("pricing", "eligible_get", 1000),
		sample("pricing", "route_wake", 4),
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
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cache activity = %+v, want %+v", got, want)
	}
}
