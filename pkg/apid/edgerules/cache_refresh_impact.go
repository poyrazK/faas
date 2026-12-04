package edgerules

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strings"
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
	before, err := client.QueryVectorStrictAt(ctx, cacheRefreshImpactQuery(rule.AppID, rule.ID, beforeEnd), beforeEnd)
	if err != nil {
		return out
	}
	after, err := client.QueryVectorStrictAt(ctx, cacheRefreshImpactQuery(rule.AppID, rule.ID, afterEnd), afterEnd)
	if err != nil {
		return out
	}
	beforeWindow, beforeSeries := cacheRefreshImpactWindowFromSamples(before, beforeEnd)
	afterWindow, afterSeries := cacheRefreshImpactWindowFromSamples(after, afterEnd)
	if beforeWindow == nil || afterWindow == nil || !maps.Equal(beforeSeries, afterSeries) {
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
	var snapshots []state.EdgeRuleSetVersion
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
		snapshots = append(snapshots, snapshot)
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
			if !stableCacheRefreshCompetitors(snapshots, current, beforeStart) {
				return nil, 0, nil
			}
			return change, versions[0].Version, nil
		}
		previousVersion, previousTime = recorded.Version, snapshot.CreatedAt
	}
	return nil, 0, nil
}

// Compare rules that could take GETs from the measured rule. The two
// windows must see the same competing selectors, including their priority.
func stableCacheRefreshCompetitors(snapshots []state.EdgeRuleSetVersion, selected state.EdgeRule, beforeStart time.Time) bool {
	afterStart := beforeStart.Add(cacheRefreshImpactWindow + time.Hour)
	var baseline []state.EdgeRule
	var haveBaseline bool
	for _, start := range []time.Time{beforeStart, afterStart} {
		until := start.Add(cacheRefreshImpactWindow)
		for _, snapshot := range snapshots {
			if !snapshot.CreatedAt.Before(until) {
				continue
			}
			from := snapshot.CreatedAt
			if from.Before(start) {
				from = start
			}
			var competitors []state.EdgeRule
			for _, rule := range snapshot.Rules {
				if !cacheRefreshRuleCanCompete(rule, selected) || rule.EdgeRuleExpired(from) {
					continue
				}
				if rule.ExpiresAt != nil && rule.ExpiresAt.Before(until) {
					return false
				}
				competitors = append(competitors, rule)
			}
			if !haveBaseline {
				baseline, haveBaseline = competitors, true
			} else if !slices.EqualFunc(baseline, competitors, sameCacheRefreshCompetitor) {
				return false
			}
			if !snapshot.CreatedAt.After(start) {
				break
			}
			until = snapshot.CreatedAt
		}
	}
	return haveBaseline
}

func cacheRefreshRuleCanCompete(rule, selected state.EdgeRule) bool {
	if rule.ID == selected.ID || rule.Kind != state.EdgeRuleKindCache ||
		!rule.Enabled || rule.Mode == state.EdgeRuleModeLog || rule.Action.Cache == nil ||
		rule.Priority > selected.Priority ||
		(len(rule.MatchMethods) != 0 && !slices.Contains(rule.MatchMethods, http.MethodGet)) ||
		(len(rule.Action.Cache.Methods) != 0 && !slices.Contains(rule.Action.Cache.Methods, http.MethodGet)) {
		return false
	}
	return cacheRefreshHostsMayOverlap(rule.MatchHost, selected.MatchHost) &&
		cacheRefreshPathsMayOverlap(rule.MatchPath, selected.MatchPath)
}

func sameCacheRefreshCompetitor(a, b state.EdgeRule) bool {
	return a.ID == b.ID && a.Priority == b.Priority && a.CreatedAt.Equal(b.CreatedAt) &&
		strings.EqualFold(a.MatchHost, b.MatchHost) && a.MatchPath == b.MatchPath &&
		maps.Equal(a.MatchHeaders, b.MatchHeaders) && reflect.DeepEqual(a.Match, b.Match)
}

func cacheRefreshHostsMayOverlap(a, b string) bool {
	if api.IsEdgeRuleAppHosts(a) || api.IsEdgeRuleAppHosts(b) {
		return true
	}
	const wildcard = "*?%_\\"
	if !strings.ContainsAny(a, wildcard) {
		return api.EdgeRuleHostMatches(b, a)
	}
	if !strings.ContainsAny(b, wildcard) {
		return api.EdgeRuleHostMatches(a, b)
	}
	// When neither pattern escapes characters, their literal suffixes
	// can establish that they cannot match the same hostname.
	if strings.Contains(a, "\\") || strings.Contains(b, "\\") {
		return true
	}
	a, b = strings.ToLower(strings.TrimSpace(a)), strings.ToLower(strings.TrimSpace(b))
	a, b = a[strings.LastIndexAny(a, wildcard)+1:], b[strings.LastIndexAny(b, wildcard)+1:]
	return strings.HasSuffix(a, b) || strings.HasSuffix(b, a)
}

func cacheRefreshPathsMayOverlap(a, b string) bool {
	if a == "" || b == "" {
		return true
	}
	const wildcard = "*?[\\"
	i, j := strings.IndexAny(a, wildcard), strings.IndexAny(b, wildcard)
	if i < 0 {
		match, err := api.MatchEdgeRulePath(b, a)
		return match || err != nil
	}
	if j < 0 {
		match, err := api.MatchEdgeRulePath(a, b)
		return match || err != nil
	}
	// Disjoint literal prefixes prove the globs cannot share a path.
	return strings.HasPrefix(a[:i], b[:j]) || strings.HasPrefix(b[:j], a[:i])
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

func cacheRefreshImpactQuery(appID, ruleID string, end time.Time) string {
	// The range starts between hour boundaries so both Prometheus 2 and 3
	// select exactly 24 hourly points for the coverage check.
	const outcomes = "eligible_get|automatic_refresh_wake|route_wake"
	series := fmt.Sprintf(`gateway_response_cache_rule_activity_total{app=%q,rule=%q,outcome=~%q}`, appID, ruleID, outcomes)
	const hourly = `(sum without(cache_activity_generation) (%s))[23h1m:1h]`
	increases := "increase(" + series + "[1h])"
	// Keep the coverage check based on actual hourly counter samples.
	coverage := fmt.Sprintf(hourly, increases)
	present := fmt.Sprintf(`group without(cache_activity_generation) (present_over_time(%s[24h]))`, series)
	incomplete := fmt.Sprintf(`(%[1]s unless (count_over_time(%[2]s) == 24)) or (count without (outcome) (%[1]s) != 3)`, present, coverage)

	totals := promql.CacheRuleActivityQuery(appID, ruleID, outcomes, cacheRefreshImpactWindow, end.Add(-cacheRefreshImpactWindow))
	return fmt.Sprintf(`(sum without(cache_activity_generation) (%s) unless on() (%s))`, totals, incomplete)
}

func cacheRefreshImpactWindowFromSamples(samples []promql.VectorSample, end time.Time) (*api.CacheRefreshImpactWindow, map[string]struct{}) {
	counts := make(map[string]float64, 3)
	series := make(map[string]struct{}, len(samples))
	for _, sample := range samples {
		outcome := sample.Labels["outcome"]
		switch outcome {
		case "eligible_get", "automatic_refresh_wake", "route_wake":
		default:
			continue
		}
		identity, err := json.Marshal(sample.Labels)
		if _, duplicate := series[string(identity)]; duplicate || err != nil ||
			!api.IsFiniteFloat(sample.Value) || sample.Value < 0 {
			return nil, nil
		}
		series[string(identity)] = struct{}{}
		counts[outcome] += sample.Value
		if counts[outcome] >= math.MaxInt64 {
			return nil, nil
		}
	}
	if len(counts) != 3 || counts["route_wake"] > counts["eligible_get"] {
		return nil, nil
	}
	return &api.CacheRefreshImpactWindow{
		From: end.Add(-cacheRefreshImpactWindow), Until: end,
		EligibleGETs: int64(math.Round(counts["eligible_get"])),
		RefreshWakes: int64(math.Round(counts["automatic_refresh_wake"])),
		RequestWakes: int64(math.Round(counts["route_wake"])),
	}, series
}
