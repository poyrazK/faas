package edgerules

import (
	"context"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	cacheRefreshImpactWindow = 24 * time.Hour
	cacheRefreshImpactSettle = 2 * time.Minute
)

func (s *Service) cacheRefreshImpact(ctx context.Context, rule state.EdgeRule, now time.Time) *api.CacheRefreshImpact {
	if rule.EdgeRuleExpired(now) {
		return &api.CacheRefreshImpact{State: "baseline_unavailable"}
	}
	history, ok := s.edgeRuleVersions()
	if !ok {
		return &api.CacheRefreshImpact{State: "baseline_unavailable"}
	}
	return compareCacheRefreshImpact(ctx, s.Host.PromQL(), history, rule, now)
}

func compareCacheRefreshImpact(ctx context.Context, client *promql.Client, history state.EdgeRuleSetVersionStore, rule state.EdgeRule, now time.Time) *api.CacheRefreshImpact {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	change, head, err := recordedCacheRefreshChange(ctx, history, rule, now)
	if err != nil {
		return &api.CacheRefreshImpact{State: "unavailable"}
	}
	if change == nil {
		return &api.CacheRefreshImpact{State: "baseline_unavailable"}
	}
	out := &api.CacheRefreshImpact{State: "collecting", Change: change}
	beforeEnd := change.ChangedAt.UTC().Truncate(time.Hour)
	afterEnd := beforeEnd.Add(time.Hour + cacheRefreshImpactWindow)
	if now.Before(afterEnd.Add(cacheRefreshImpactSettle)) {
		return out
	}
	out.State = "unavailable"
	if client == nil {
		return out
	}
	query := cacheRefreshImpactQuery(rule.AppID, rule.ID)
	before, err := client.QueryVectorStrictAt(ctx, query, beforeEnd)
	if err != nil {
		return out
	}
	after, err := client.QueryVectorStrictAt(ctx, query, afterEnd)
	if err != nil {
		return out
	}
	beforeWindow := cacheRefreshImpactWindowFromSamples(before, beforeEnd)
	afterWindow := cacheRefreshImpactWindowFromSamples(after, afterEnd)
	if beforeWindow == nil || afterWindow == nil {
		return out
	}
	// A concurrent rule edit can invalidate the history we just measured.
	latest, err := history.LatestEdgeRuleSetVersion(ctx, rule.AppID)
	if err != nil || latest != head {
		return out
	}
	out.Before, out.After = beforeWindow, afterWindow
	switch {
	case min(beforeWindow.EligibleGETs, afterWindow.EligibleGETs) < 20:
		out.State = "low_traffic"
	case math.Abs(float64(afterWindow.EligibleGETs)-float64(beforeWindow.EligibleGETs)) > 0.20*float64(beforeWindow.EligibleGETs):
		out.State = "traffic_changed"
	default:
		out.State = "ready"
	}
	return out
}

func recordedCacheRefreshChange(ctx context.Context, history state.EdgeRuleSetVersionStore, current state.EdgeRule, now time.Time) (*api.CacheRefreshImpactChange, int, error) {
	versions, err := history.ListEdgeRuleSetVersions(ctx, current.AppID, edgeRuleVersionListLimit)
	if err != nil || len(versions) == 0 {
		return nil, 0, err
	}
	expected := current
	previousTime := now
	previousVersion := versions[0].Version + 1
	var change *api.CacheRefreshImpactChange
	var beforeStart time.Time
	for _, recorded := range versions {
		if recorded.Version != previousVersion-1 || recorded.CreatedAt.IsZero() || recorded.CreatedAt.After(previousTime) {
			return nil, 0, nil
		}
		snapshot, err := history.GetEdgeRuleSetVersion(ctx, current.AppID, recorded.Version)
		if err != nil {
			return nil, 0, err
		}
		if snapshot.Version != recorded.Version || !snapshot.CreatedAt.Equal(recorded.CreatedAt) ||
			snapshot.AppID != current.AppID || len(snapshot.Rules) != snapshot.RuleCount {
			return nil, 0, nil
		}
		i := slices.IndexFunc(snapshot.Rules, func(r state.EdgeRule) bool { return r.ID == current.ID })
		if i < 0 {
			return nil, 0, nil
		}
		historical := snapshot.Rules[i]
		if !sameCacheRefreshPolicy(historical, expected, false) {
			// Only use a recorded mode transition between active versions of
			// the same cache rule. The stale settings may be adjusted with the
			// mode because only-when-awake requires a specific combination.
			if recorded.Version == versions[0].Version || change != nil ||
				!sameCacheRefreshPolicy(historical, current, true) ||
				historical.Action.Cache.RefreshOnlyWhenAwake == current.Action.Cache.RefreshOnlyWhenAwake {
				return nil, 0, nil
			}
			change = &api.CacheRefreshImpactChange{
				ChangedAt:           previousTime,
				BeforeOnlyWhenAwake: historical.Action.Cache.RefreshOnlyWhenAwake,
				AfterOnlyWhenAwake:  current.Action.Cache.RefreshOnlyWhenAwake,
			}
			beforeStart = previousTime.UTC().Truncate(time.Hour).Add(-cacheRefreshImpactWindow)
			expected = historical
		}
		if change != nil && !snapshot.CreatedAt.After(beforeStart) {
			return change, versions[0].Version, nil
		}
		previousVersion, previousTime = recorded.Version, snapshot.CreatedAt
	}
	return nil, 0, nil
}

func sameCacheRefreshPolicy(a, b state.EdgeRule, allowModeChange bool) bool {
	if a.Kind != state.EdgeRuleKindCache || b.Kind != state.EdgeRuleKindCache ||
		!a.Enabled || !b.Enabled || a.Mode == state.EdgeRuleModeLog || b.Mode == state.EdgeRuleModeLog ||
		a.Action.Cache == nil || b.Action.Cache == nil ||
		a.AppID != b.AppID || a.AccountID != b.AccountID || a.Priority != b.Priority ||
		a.MatchHost != b.MatchHost || a.MatchPath != b.MatchPath ||
		!slices.Equal(a.MatchMethods, b.MatchMethods) || !maps.Equal(a.MatchHeaders, b.MatchHeaders) ||
		!reflect.DeepEqual(a.Match, b.Match) || !sameCacheRuleExpiry(a.ExpiresAt, b.ExpiresAt) {
		return false
	}
	left, right := *a.Action.Cache, *b.Action.Cache
	if !slices.Equal(left.VaryOn, right.VaryOn) || !slices.Equal(left.Methods, right.Methods) ||
		left.MaxAgeSeconds != right.MaxAgeSeconds {
		return false
	}
	return allowModeChange || (left.RefreshOnlyWhenAwake == right.RefreshOnlyWhenAwake &&
		left.StaleWhileRevalidateSeconds == right.StaleWhileRevalidateSeconds && left.StaleIfErrorSeconds == right.StaleIfErrorSeconds)
}

func sameCacheRuleExpiry(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func cacheRefreshImpactQuery(appID, ruleID string) string {
	// The range starts between hour boundaries so both Prometheus 2 and 3
	// select exactly the 24 hourly increases ending in the requested window.
	hours := fmt.Sprintf(`(sum by (outcome) (increase(gateway_response_cache_rule_activity_total{app=%q,rule=%q,outcome=~"eligible_get|refresh_wake|route_wake"}[1h])))[23h1m:1h]`, appID, ruleID)
	return fmt.Sprintf(`sum_over_time(%[1]s) and on(outcome) (count_over_time(%[1]s) == 24)`, hours)
}

func cacheRefreshImpactWindowFromSamples(samples []promql.VectorSample, end time.Time) *api.CacheRefreshImpactWindow {
	counts := make(map[string]int64, 3)
	for _, sample := range samples {
		outcome := sample.Labels["outcome"]
		switch outcome {
		case "eligible_get", "refresh_wake", "route_wake":
		default:
			continue
		}
		if _, duplicate := counts[outcome]; duplicate || !api.IsFiniteFloat(sample.Value) ||
			sample.Value < 0 || sample.Value >= math.MaxInt64 {
			return nil
		}
		counts[outcome] = int64(math.Round(sample.Value))
	}
	if len(counts) != 3 || counts["route_wake"] > counts["eligible_get"] {
		return nil
	}
	return &api.CacheRefreshImpactWindow{
		From: end.Add(-cacheRefreshImpactWindow), Until: end,
		EligibleGETs: counts["eligible_get"], RefreshWakes: counts["refresh_wake"], RequestWakes: counts["route_wake"],
	}
}
