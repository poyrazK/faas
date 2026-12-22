package mcpmanagement

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// RecoveryRecurrence compares a failing route to the immediately preceding
// closed window. A repeated signal alone does not establish a relapse.
type RecoveryRecurrence struct {
	Status   string                `json:"status"`
	Reason   string                `json:"reason,omitempty"`
	Window   *scopedIncidentWindow `json:"window,omitempty"`
	Requests int64                 `json:"requests,omitempty"`
	Value    *float64              `json:"value,omitempty"`
}

func unknownRecurrence(reason string) *RecoveryRecurrence {
	return &RecoveryRecurrence{Status: "inconclusive", Reason: reason}
}

func (m *management) checkRecoveryRecurrence(ctx context.Context, out *RecoveryVerification, environment string) (*RecoveryRecurrence, error) {
	if out.Route == nil || out.Change == nil || out.CurrentWindow == nil || len(out.ServingDeploymentIDs) != 1 {
		return unknownRecurrence("single_route_release_required"), nil
	}
	end := out.CurrentWindow.Start
	if end.Add(-api.AppHealthMetricsWindow).Before(out.Change.At) {
		return unknownRecurrence("change_boundary"), nil
	}
	options := api.DebugRouteRecoveryOptions{}
	if out.Latency != nil {
		options.Signal, options.StartupGroup = "latency", out.StartupGroup
	}
	readCtx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	e, err := m.client.GetAppDebugRouteRecoveryWithOptions(readCtx, out.App, environment, *out.Route, end, options)
	if recoveryReadBlocked(err) {
		return nil, err
	}
	if err != nil || !routeEvidenceMatches(e, out.AppID, out.Scope, out.ProjectID, out.EnvironmentID, *out.Route, end, out.ServingDeploymentIDs) || e.Coverage != "observed_only" || e.Reason != "" {
		return unknownRecurrence("previous_window_unavailable"), nil
	}
	result := &RecoveryRecurrence{Status: "persisting", Window: &scopedIncidentWindow{Start: e.WindowStart, End: e.WindowEnd}, Requests: e.RequestCount}
	if l := out.Latency; l != nil {
		if !validRecoveryLatencyMeasurement(e) || e.RequestCount < api.RouteHealthMinLatencyRequests {
			return unknownRecurrence("previous_latency_unavailable"), nil
		}
		p95, target := e.Latency.P95MS, l.TargetP95MS
		if out.StartupGroup != "" {
			if e.StartupBreakdown == nil || !validLatencyStartupWindow(*e.StartupBreakdown, e.RequestCount) {
				return unknownRecurrence("previous_group_unavailable"), nil
			}
			cohort := latencyStartupWindowForGroup(*e.StartupBreakdown, out.StartupGroup)
			saved := latencyStartupWindowForGroup(l.StartupBreakdown.Before.DebugRouteLatencyStartupWindow, out.StartupGroup)
			if cohort.P95MS == nil || saved.P95MS == nil {
				return unknownRecurrence("insufficient_traffic"), nil
			}
			p95, target, result.Requests = *cohort.P95MS, routeLatencyTarget(*saved.P95MS), cohort.RequestCount
		}
		result.Value = new(float64(p95))
		if p95 <= target {
			result.Status = "recurred"
		}
		return result, nil
	}
	prior := observeRecoveryRoute(e)
	if prior == nil {
		return unknownRecurrence("previous_counts_unavailable"), nil
	}
	check := RecoveryVerification{Current: prior}
	check.assessCounts()
	if check.Verdict == "inconclusive" {
		return unknownRecurrence(check.Reason), nil
	}
	result.Value = prior.ErrorRatePct
	if check.Verdict == "recovered" {
		result.Status = "recurred"
	}
	return result, nil
}

// The final deployment read also bounds the earlier optional comparison.
// A recent handoff may invalidate only that window.
func (r *RecoveryRecurrence) checkServingPeriod(after time.Time) {
	if r != nil && r.Window != nil && r.Window.Start.Before(after) {
		*r = *unknownRecurrence("serving_period_unconfirmed")
	}
}
