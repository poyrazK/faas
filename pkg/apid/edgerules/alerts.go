package edgerules

// ADR-1192: alert rules on edge-rule activity. The alert handlers stay in
// apidserver; the edge-rule specific shape check and rule lookup live here.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ValidateActivityAlert checks the window and selector for metrics scoped
// to edge rules. Mirrors the alert_rules_edge_rule_chk constraint.
func ValidateActivityAlert(metric, edgeRuleID, windowSpec string) *api.Problem {
	if !api.IsEdgeRuleAlertMetric(metric) {
		if edgeRuleID != "" {
			return api.ErrAlertRuleInvalid("edge_rule_id applies only to edge-rule activity and cache refresh wake alerts")
		}
		return nil
	}
	if metric == api.AlertMetricCacheRefreshWakes && edgeRuleID == "" {
		return api.ErrAlertRuleInvalid("cache refresh wake alerts require edge_rule_id")
	}
	ok := false
	for _, w := range api.EdgeRuleAlertWindowSpecs {
		ok = ok || w == windowSpec
	}
	if !ok {
		if metric == api.AlertMetricCacheRefreshWakes {
			return api.ErrAlertRuleInvalid(fmt.Sprintf("cache refresh wake alerts use window_spec %s", strings.Join(api.EdgeRuleAlertWindowSpecs, ", ")))
		}
		return api.ErrAlertRuleInvalid(fmt.Sprintf("edge-rule activity alerts use window_spec %s (hit counts are hourly, kept 14 days)", strings.Join(api.EdgeRuleAlertWindowSpecs, ", ")))
	}
	if edgeRuleID != "" {
		if _, err := uuid.Parse(edgeRuleID); err != nil {
			return api.ErrAlertRuleInvalid("edge_rule_id is not a valid id")
		}
	}
	return nil
}

func ValidateCacheRefreshWakeThreshold(metric, comparison string, threshold float64) *api.Problem {
	if metric == api.AlertMetricCacheRefreshWakes &&
		((comparison != "gte" && comparison != "gt") || !api.IsFiniteFloat(threshold) || threshold < 1 || math.Trunc(threshold) != threshold) {
		return api.ErrAlertRuleInvalid("cache refresh wake alerts require gt or gte and a positive whole-number threshold")
	}
	return nil
}

// ResolveActivityAlertRule returns the canonical id of an app's edge rule
// for an activity alert, so the evaluator compares ids in one form. A rule
// of another app is reported as not found.
func (s *Service) ResolveActivityAlertRule(ctx context.Context, appID, ruleID, metric string) (string, *api.Problem) {
	rule, err := s.Host.Store().GetEdgeRuleByID(ctx, ruleID)
	if errors.Is(err, state.ErrNotFound) || (err == nil && rule.AppID != appID) {
		return "", api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such edge rule on this app")
	}
	if err != nil {
		return "", api.ErrInternal("edge-rule activity alerts")
	}
	if metric == api.AlertMetricCacheRefreshWakes && rule.Kind != state.EdgeRuleKindCache {
		return "", api.ErrAlertRuleInvalid("choose a cache rule for a cache refresh wake alert")
	}
	return rule.ID, nil
}
