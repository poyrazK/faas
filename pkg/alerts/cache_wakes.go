package alerts

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

func (e *Evaluator) cacheRuleForAlert(ctx context.Context, rule state.AlertRule) (state.EdgeRule, error) {
	store, ok := e.store.(interface {
		GetEdgeRuleByID(context.Context, string) (state.EdgeRule, error)
	})
	if !ok || rule.AppID == "" || rule.EdgeRuleID == "" {
		return state.EdgeRule{}, errors.New("cache alert rule lookup unavailable")
	}
	edge, err := store.GetEdgeRuleByID(ctx, rule.EdgeRuleID)
	if err != nil {
		return state.EdgeRule{}, err
	}
	if edge.AppID != rule.AppID || edge.AccountID != rule.AccountID || edge.Kind != state.EdgeRuleKindCache {
		return state.EdgeRule{}, errors.New("expected an owned cache rule")
	}
	return edge, nil
}

func (e *Evaluator) observeCacheRefreshWakes(ctx context.Context, rule state.AlertRule) (float64, bool, string) {
	window := string(rule.WindowSpec)
	if !slices.Contains(api.EdgeRuleAlertWindowSpecs, window) {
		return 0, false, skipDegraded
	}
	edge, err := e.cacheRuleForAlert(ctx, rule)
	if errors.Is(err, state.ErrNotFound) {
		return 0, false, ""
	}
	if err != nil {
		e.log.Warn("alerts: read cache rule", "rule", rule.ID, "err", err)
		return 0, false, skipDegraded
	}
	now := e.now()
	if !edge.Enabled || edge.Mode == state.EdgeRuleModeLog || edge.EdgeRuleExpired(now) {
		return 0, false, ""
	}
	client, ok := e.promQL.(interface {
		QueryVectorStrictAt(context.Context, string, time.Time) ([]promql.VectorSample, error)
	})
	if !ok {
		return 0, false, skipDegraded
	}
	series := fmt.Sprintf(`gateway_response_cache_rule_activity_total{app=%q,rule=%q,outcome="refresh_wake"}`, edge.AppID, edge.ID)
	// A counter first scraped during the window may already include a wake.
	// Use its observed total when there is no pre-window baseline, and keep
	// the reset-aware increase for counters with a baseline or a reset.
	query := fmt.Sprintf(`sum((max_over_time(%[1]s[%[2]s]) unless count_over_time(%[1]s[5m] offset %[2]s) unless (resets(%[1]s[%[2]s]) > 0)) or increase(%[1]s[%[2]s]))`,
		series, window)
	samples, err := client.QueryVectorStrictAt(ctx, query, now)
	if err != nil {
		e.log.Warn("alerts: read cache refresh wake counts", "rule", rule.ID, "err", err)
		return 0, false, skipDegraded
	}
	if len(samples) != 1 || !api.IsFiniteFloat(samples[0].Value) || samples[0].Value < 0 {
		return 0, false, skipDegraded
	}
	// Use the same rounded counter estimate shown in Cache activity.
	observed := math.Round(samples[0].Value)
	return observed, compareFloat(observed, rule.Comparison, rule.Threshold), ""
}

func cacheWakeSettingsPath(slug, edgeRuleID string) string {
	return "/dashboard/apps/" + url.PathEscape(slug) + "?tab=Wakes&cacheRule=" + url.QueryEscape(edgeRuleID)
}
