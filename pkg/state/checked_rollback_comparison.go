package state

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routehealth"
)

func rollbackStageComparison(report api.RouteMonitorReport, observations []api.RouteHealthFinding, routing api.RollbackRouting, window time.Duration) *api.RollbackStageComparison {
	if !routing.Confirmed() || report.ObservationAnchor == nil || !report.ObservationAnchor.Equal(*routing.AppliedAt) {
		return nil
	}
	windows := routehealth.WindowsOfLength(report.CheckedAt, window)
	if windows[0].Start.Before(*routing.AppliedAt) {
		return nil
	}
	result := &api.RollbackStageComparison{
		RouteGeneration: routing.Generation, ObserveAfter: *routing.AppliedAt, Status: "observed",
	}
	if report.Status == "unknown" && report.Reason != "evidence_incomplete_or_unsettled" {
		result.Status, result.Reason = "insufficient_evidence", report.Reason
		return result
	}
	if len(observations) != len(report.Routes) || len(observations) == 0 {
		result.Status, result.Reason = "insufficient_evidence", "mismatched_windows"
		return result
	}
	for i, observation := range observations {
		route := report.Routes[i].Route
		if observation.Method != route.Method || observation.Path != route.Path || len(observation.Windows) != len(windows) {
			result.Status, result.Reason = "insufficient_evidence", "mismatched_windows"
			continue
		}
		comparison := api.RollbackRouteComparison{Method: route.Method, Path: route.Path}
		for j, w := range observation.Windows {
			entry := api.RollbackComparisonWindow{Start: windows[j].Start, End: windows[j].End,
				ErrorStatus: "insufficient_evidence", LatencyStatus: "insufficient_evidence"}
			if w.Start.Equal(entry.Start) && w.End.Equal(entry.End) {
				entry.Target = rollbackComparisonMetrics(w.Candidate)
				entry.Predecessor = rollbackComparisonMetrics(w.Stable)
				if entry.Target.HTTP5xxRatePct != nil && entry.Predecessor.HTTP5xxRatePct != nil {
					entry.ErrorStatus = "observed"
				}
				if entry.Target.P95LatencyMS != nil && entry.Predecessor.P95LatencyMS != nil {
					entry.LatencyStatus = "observed"
				}
				if (entry.ErrorStatus != "observed" || entry.LatencyStatus != "observed") && result.Reason == "" {
					result.Status, result.Reason = "insufficient_evidence", "insufficient_samples"
				}
			} else {
				result.Status, result.Reason = "insufficient_evidence", "mismatched_windows"
			}
			comparison.Windows = append(comparison.Windows, entry)
		}
		result.Routes = append(result.Routes, comparison)
	}
	return result
}

func rollbackComparisonMetrics(counts api.RouteHealthCounts) api.RollbackComparisonMetrics {
	metrics := api.RollbackComparisonMetrics{
		Requests: counts.Requests, ServerErrors: counts.ServerErrors, LatencyRequests: routehealth.LatencySamples(counts),
	}
	if metrics.Requests >= api.RouteHealthMinRequests && metrics.ServerErrors >= 0 && metrics.ServerErrors <= metrics.Requests {
		rate := 100 * float64(metrics.ServerErrors) / float64(metrics.Requests)
		metrics.HTTP5xxRatePct = &rate
	}
	if p95 := counts.P95LatencyMS; metrics.LatencyRequests >= api.RouteHealthMinLatencyRequests &&
		metrics.LatencyRequests <= metrics.Requests && p95 != nil && *p95 >= 0 && !math.IsInf(*p95, 0) {
		metrics.P95LatencyMS = p95
	}
	return metrics
}

func saveRollbackStageComparison(ctx context.Context, tx pgx.Tx, operation string, percent int, comparison *api.RollbackStageComparison) error {
	raw, err := json.Marshal(comparison)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE deployment_rollback_operations
		SET progressive_route_comparisons=jsonb_set(progressive_route_comparisons, ARRAY[$2::text], $3::jsonb)
		WHERE id=$1 AND (progressive_route_comparisons -> $2::text) IS DISTINCT FROM $3::jsonb`,
		operation, strconv.Itoa(percent), raw)
	return err
}

func attachRollbackStageComparisons(r *api.RollbackOperation, comparisons map[string]api.RollbackStageComparison) {
	for i := range r.Stages {
		stage := &r.Stages[i]
		comparison, ok := comparisons[strconv.Itoa(stage.TrafficPercent)]
		if ok && stage.Routing.Confirmed() && stage.Routing.Generation == comparison.RouteGeneration &&
			stage.Routing.AppliedAt.Equal(comparison.ObserveAfter) {
			stage.Comparison = &comparison
		}
	}
}
