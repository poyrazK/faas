package state

import (
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routehealth"
)

func pendingRollbackRegressionGuard(route *api.RollbackRouting) *api.RollbackRegressionGuard {
	guard := &api.RollbackRegressionGuard{Status: "checking", Reason: "awaiting_gateways"}
	if route.Confirmed() {
		guard.Reason = "awaiting_windows"
		guard.RouteGeneration, guard.ObserveAfter = route.Generation, route.AppliedAt
	}
	return guard
}

func assessRollbackRegression(stage *api.RollbackStage, report api.RouteMonitorReport, comparisons []api.RouteHealthFinding, diagnostic *api.RollbackStageComparison) string {
	guard := pendingRollbackRegressionGuard(stage.Routing)
	stage.RegressionGuard = guard
	if diagnostic == nil {
		return ""
	}
	if diagnostic.Reason != "" && diagnostic.Reason != "insufficient_samples" {
		guard.Reason = diagnostic.Reason
		return ""
	}
	if stage.Traffic.WindowStart == nil || !guard.MatchesRouting(stage.Routing) {
		guard.Reason = "evidence_unavailable"
		return ""
	}
	if stage.TrafficWindowDuration() != api.RouteHealthWindow {
		guard.WindowStart, guard.WindowEnd = stage.Traffic.WindowStart, stage.Traffic.WindowEnd
	}

	// Both gates read the same settled buckets. Apply the canary comparison
	// thresholds to each signal selected by the pinned monitor budgets.
	relative := api.RouteHealthReport{Routes: make([]api.RouteHealthFinding, len(comparisons))}
	for i, finding := range comparisons {
		relative.Routes[i] = api.RouteHealthFinding{
			Method: finding.Method, Path: finding.Path, Windows: finding.Windows,
			CheckLatency: report.Routes[i].Route.MaxP95MS > 0,
		}
	}
	routehealth.Evaluate(&relative, guard.ObserveAfter, "")
	guard.Status, guard.Reason = "passed", "comparisons_healthy"
	for i, finding := range relative.Routes {
		route := report.Routes[i].Route
		signals := []struct {
			enabled                      bool
			metric, status, reason, code string
		}{
			{route.Max5xxRateBPS != nil, "5xx", finding.ErrorStatus, finding.ErrorReason, "rollback_stage_5xx_regression"},
			{route.MaxP95MS > 0, "p95", finding.LatencyStatus, finding.LatencyReason, "rollback_stage_latency_regression"},
		}
		for _, signal := range signals {
			if !signal.enabled || signal.status == "healthy" {
				continue
			}
			if signal.status == "regressed" {
				guard.Status, guard.Reason = "failed", signal.reason
				guard.Method, guard.Path, guard.Metric = route.Method, route.Path, signal.metric
				return signal.code
			}
			if guard.Status == "passed" {
				guard.Status, guard.Reason = "checking", signal.reason
				guard.Method, guard.Path, guard.Metric = route.Method, route.Path, signal.metric
				for _, window := range finding.Windows {
					if signal.metric == "5xx" && window.ErrorStatus == "unknown" {
						guard.Reason = window.ErrorReason
						break
					}
					if signal.metric == "p95" && window.LatencyStatus == "unknown" {
						guard.Reason = window.LatencyReason
						break
					}
				}
			}
		}
	}
	return ""
}

// Allow longer evidence to resolve sparse counts only. An adverse minute or
// an unavailable measurement must remain visible to the short-window gate.
func rollbackStageSamplesSparse(report api.RouteMonitorReport, comparisons []api.RouteHealthFinding) bool {
	sparse := false
	for i, finding := range report.Routes {
		for j, absolute := range finding.Windows {
			relative := comparisons[i].Windows[j]
			errors, latency := finding.Route.Max5xxRateBPS != nil, finding.Route.MaxP95MS > 0
			for _, signal := range []struct {
				enabled        bool
				status, reason string
			}{
				{errors, absolute.ErrorStatus, absolute.ErrorReason}, {latency, absolute.LatencyStatus, absolute.LatencyReason},
				{errors, relative.ErrorStatus, relative.ErrorReason}, {latency, relative.LatencyStatus, relative.LatencyReason},
			} {
				switch {
				case !signal.enabled || signal.status == "healthy":
				case signal.status == "unknown" && (signal.reason == "insufficient_requests" || signal.reason == "insufficient_latency_requests"):
					sparse = true
				default:
					return false
				}
			}
		}
	}
	return sparse
}
