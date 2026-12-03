package edgerules

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) cacheActivity(ctx context.Context, app state.App, window string, from, until time.Time) *api.EdgeRuleCacheActivity {
	out := &api.EdgeRuleCacheActivity{From: from, Until: until, Rules: []api.EdgeRuleCacheActivityRow{}}
	client := s.Host.PromQL()
	if client == nil {
		return out
	}
	rules, err := s.Host.Store().ListEdgeRulesForApp(ctx, app.ID)
	if err != nil {
		return out
	}
	owned := make(map[string]bool, len(rules))
	for _, rule := range rules {
		if rule.Kind == state.EdgeRuleKindCache && rule.AppID == app.ID && rule.AccountID == app.AccountID {
			owned[rule.ID] = true
		}
	}
	if len(owned) == 0 {
		out.Available = true
		return out
	}
	// window is from edgeRuleStatsWindows. app.ID is resolved by the app loader.
	wakes := promql.CacheRefreshWakeIncrease(app.ID, "", window, from)
	query := fmt.Sprintf(`sum by (rule, outcome) ((%s) or increase(gateway_response_cache_rule_activity_total{app=%q,outcome!="refresh_wake"}[%s]))`, wakes, app.ID, window)
	samples, err := client.QueryVectorStrictAt(ctx, query, until)
	if err != nil {
		return out
	}
	out.Available = true
	out.Rules = cacheActivityRows(samples, owned)
	return out
}

func cacheActivityRows(samples []promql.VectorSample, owned map[string]bool) []api.EdgeRuleCacheActivityRow {
	byRule := make(map[string]api.EdgeRuleCacheActivityRow)
	for _, sample := range samples {
		id := sample.Labels["rule"]
		if !owned[id] || sample.Value < 0 || sample.Value >= math.MaxInt64 ||
			math.IsNaN(sample.Value) || math.IsInf(sample.Value, 0) {
			continue
		}
		row := byRule[id]
		row.RuleID = id
		count := int64(math.Round(sample.Value))
		switch sample.Labels["outcome"] {
		case "edge_response":
			row.EdgeResponses = count
		case "origin_request":
			row.OriginRequests = count
		case "refresh_wake":
			row.RefreshWakes = count
		case "bypass_credentials":
			row.BypassCredentials = count
		case "bypass_request":
			row.BypassRequest = count
		case "eligible_get":
			row.EligibleGETs = count
		case "route_wake":
			row.RouteWakes = count
		case "route_wake_expired", "route_wake_missing", "route_wake_store_unavailable":
			if row.RouteWakeReasons == nil {
				row.RouteWakeReasons = &api.EdgeRuleCacheWakeReasons{}
			}
			switch sample.Labels["outcome"] {
			case "route_wake_expired":
				row.RouteWakeReasons.ExpiredCopy = count
			case "route_wake_missing":
				row.RouteWakeReasons.NoUsableCopy = count
			case "route_wake_store_unavailable":
				row.RouteWakeReasons.CacheStoreUnavailable = count
			}
		case "wake_refilled":
			row.WakeRefilled = count
		case "wake_refill_skipped":
			row.WakeRefillSkipped = count
		case "wake_refill_origin":
			row.WakeRefillOriginRequests = count
		case "wake_refill_used":
			row.WakeRefillUsed = &count
		default:
			continue
		}
		byRule[id] = row
	}
	rows := make([]api.EdgeRuleCacheActivityRow, 0, len(byRule))
	for _, row := range byRule {
		row.RouteWakeReasons = completeCacheWakeReasons(row.RouteWakes, row.RouteWakeReasons)
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].RuleID < rows[j].RuleID })
	return rows
}

func completeCacheWakeReasons(wakes int64, reasons *api.EdgeRuleCacheWakeReasons) *api.EdgeRuleCacheWakeReasons {
	if wakes == 0 {
		return nil
	}
	if reasons == nil {
		return &api.EdgeRuleCacheWakeReasons{Unknown: wakes}
	}
	unattributed := wakes - reasons.ExpiredCopy
	if unattributed < reasons.NoUsableCopy || unattributed-reasons.NoUsableCopy < reasons.CacheStoreUnavailable {
		// Independently sampled or rounded counters can exceed the total.
		// Report unknown when the attribution cannot be reconciled.
		return &api.EdgeRuleCacheWakeReasons{Unknown: wakes}
	}
	reasons.Unknown = unattributed - reasons.NoUsableCopy - reasons.CacheStoreUnavailable
	return reasons
}
