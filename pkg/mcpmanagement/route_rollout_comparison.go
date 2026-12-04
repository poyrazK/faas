package mcpmanagement

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// RouteRolloutComparison pairs observed route counts with a read-only rollout handoff.
type RouteRolloutComparison struct {
	api.DebugRouteRolloutComparison
	Status      string            `json:"status"`
	Summary     string            `json:"summary"`
	Inspect     *Recovery         `json:"inspect,omitempty"`
	ReleaseDiff *RouteReleaseDiff `json:"release_diff,omitempty"`
}

func projectRouteRolloutComparison(e api.DebugRouteRecoveryEvidence) *RouteRolloutComparison {
	out := &RouteRolloutComparison{Status: "inconclusive"}
	c := e.RolloutComparison
	if c == nil {
		out.Reason, out.Summary = "rollout_unavailable", "A recorded rollout comparison is unavailable."
		return out
	}
	if !validRouteRolloutComparison(e, c) {
		out.Reason, out.Summary = "comparison_unavailable", "The rollout evidence could not be verified for this route."
		return out
	}
	out.DebugRouteRolloutComparison = *c
	if c.DeploymentID != "" {
		out.Inspect = &Recovery{Action: "inspect", Tool: "gregale_get_deployment", Arguments: map[string]any{"deployment_id": c.DeploymentID}}
	}
	if c.Reason != "" {
		out.Summary = routeRolloutReason(c.Reason)
		return out
	}
	before, after := c.Before, c.After
	if before.RequestCount < api.AppHealthMinRequests || after.RequestCount < api.AppHealthMinRequests {
		out.Reason, out.Summary = "insufficient_traffic", "The rollout windows have too few observed requests to compare."
		return out
	}
	beforeElevated, afterElevated := routeRolloutWindowElevated(before), routeRolloutWindowElevated(after)
	switch {
	case beforeElevated && before.ServerErrors < api.AppHealthMinServerErrors || afterElevated && after.ServerErrors < api.AppHealthMinServerErrors:
		out.Reason, out.Summary = "insufficient_error_samples", "A rollout window had an elevated error rate with too few 5xx to assess it."
	case !afterElevated:
		out.Status, out.Summary = "post_rollout_below_threshold", "The first full window after rollout was below the recurring 5xx threshold."
	case beforeElevated:
		out.Status, out.Summary = "already_failing", "Both rollout windows met the recurring 5xx threshold."
	default:
		out.Status, out.Summary = "worsened", "The route crossed the recurring 5xx threshold after this rollout."
	}
	return out
}

func validRouteRolloutComparison(e api.DebugRouteRecoveryEvidence, c *api.DebugRouteRolloutComparison) bool {
	if c.Reason != "" && routeRolloutReason(c.Reason) == "" {
		return false
	}
	if c.DeploymentID == "" {
		return c.Reason != "" && c.StartedAt == nil && c.CompletedAt == nil && c.Before == nil && c.After == nil
	}
	if c.StartedAt == nil || c.CompletedAt == nil || c.CompletedAt.Before(*c.StartedAt) || c.CompletedAt.After(e.WindowEnd) ||
		len(e.ServingDeploymentIDs) != 1 || c.DeploymentID != e.ServingDeploymentIDs[0] ||
		validateSegment(c.DeploymentID, "deployment_id") != nil {
		return false
	}
	beforeEnd, afterStart := api.DebugRouteRolloutWindowBounds(*c.StartedAt, *c.CompletedAt)
	if beforeEnd.Add(-api.AppHealthMetricsWindow).Before(e.WindowEnd.Add(-api.DebugRouteRolloutLookback)) {
		return false
	}
	if c.Before != nil && (!validRouteRolloutWindow(c.Before, beforeEnd) || c.Before.DeploymentID == c.DeploymentID) {
		return false
	}
	afterEnd := afterStart.Add(api.AppHealthMetricsWindow)
	if c.After != nil && (afterEnd.After(e.WindowEnd) || !validRouteRolloutWindow(c.After, afterEnd) || c.After.DeploymentID != c.DeploymentID) {
		return false
	}
	return c.Reason != "" || c.Before != nil && c.After != nil
}

func validRouteRolloutWindow(w *api.DebugRouteRolloutWindow, end time.Time) bool {
	return w.WindowEnd.Equal(end) && w.WindowStart.Equal(end.Add(-api.AppHealthMetricsWindow)) &&
		w.RequestCount >= 0 && w.ServerErrors >= 0 && w.ServerErrors <= w.RequestCount &&
		(w.DeploymentID == "" && w.RequestCount == 0 || validateSegment(w.DeploymentID, "deployment_id") == nil)
}

func routeRolloutWindowElevated(w *api.DebugRouteRolloutWindow) bool {
	return 100*float64(w.ServerErrors)/float64(w.RequestCount) >= api.AppHealthWarningErrorRatePct
}

func routeRolloutReason(reason string) string {
	switch reason {
	case "split_traffic":
		return "Traffic was split across releases in the serving scope or a comparison window."
	case "rollout_unavailable":
		return "A completed rollout with a recorded traffic boundary is unavailable."
	case "rollout_outside_lookback":
		return "The rollout windows fall outside the one-hour comparison range."
	case "traffic_changed_since_rollout":
		return "The current release received a later traffic promotion."
	case "post_rollout_window_pending":
		return "The first full post-rollout window has yet to close."
	case "telemetry_incomplete":
		return "A rollout window has an unresolved telemetry gap."
	case "route_attribution_incomplete":
		return "Some requests could not be attributed to the selected route and scope."
	case "serving_release_mismatch":
		return "A rollout window did not match the expected change of release."
	case "comparison_unavailable":
		return "Retained rollout counts are unavailable."
	default:
		return ""
	}
}
