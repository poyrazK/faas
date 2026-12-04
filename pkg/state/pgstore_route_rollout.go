package state

import (
	"cmp"
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

func readDebugRouteRollout(ctx context.Context, tx pgx.Tx, accountID string, evidence api.DebugRouteRecoveryEvidence) *api.DebugRouteRolloutComparison {
	out := readDebugRouteRolloutBoundary(ctx, tx, evidence.AppID, evidence.Scope, evidence.WindowEnd, evidence.ServingDeploymentIDs)
	if out.Reason != "" {
		return out
	}
	beforeEnd, afterStart := api.DebugRouteRolloutWindowBounds(*out.StartedAt, *out.CompletedAt)
	beforeStart, afterEnd := beforeEnd.Add(-api.AppHealthMetricsWindow), afterStart.Add(api.AppHealthMetricsWindow)
	var beforeReason, afterReason string
	out.Before, beforeReason = readDebugRouteRolloutWindow(ctx, tx, accountID, evidence, beforeStart, beforeEnd)
	if out.Before != nil && out.Before.DeploymentID == out.DeploymentID {
		out.Before, beforeReason = nil, "serving_release_mismatch"
	}
	if afterEnd.After(evidence.WindowEnd) {
		afterReason = "post_rollout_window_pending"
	} else {
		out.After, afterReason = readDebugRouteRolloutWindow(ctx, tx, accountID, evidence, afterStart, afterEnd)
		if out.After != nil {
			switch out.After.DeploymentID {
			case "":
				out.After.DeploymentID = out.DeploymentID
			case out.DeploymentID:
			default:
				out.After, afterReason = nil, "serving_release_mismatch"
			}
		}
	}
	out.Reason = cmp.Or(beforeReason, afterReason)
	return out
}

func readDebugRouteRolloutBoundary(ctx context.Context, tx pgx.Tx, appID, scope string, until time.Time, serving []string) *api.DebugRouteRolloutComparison {
	out := &api.DebugRouteRolloutComparison{}
	if len(serving) != 1 {
		out.Reason = "split_traffic"
		return out
	}
	id := serving[0]
	var started, completed, promoted *time.Time
	var canarySteps, percent int
	var state string
	err := tx.QueryRow(ctx, `SELECT rollout_started_at, rollout_completed_at, promoted_at, canary_total_steps, traffic_percent, rollout_state
		FROM deployments WHERE id=$1::text::uuid AND app_id=$2::text::uuid AND scope=$3 AND deleted_at IS NULL`,
		id, appID, scope).Scan(&started, &completed, &promoted, &canarySteps, &percent, &state)
	switch {
	case err != nil:
		out.Reason = "comparison_unavailable"
	case percent != 100:
		out.Reason = "split_traffic"
	case state != "complete" || completed == nil || canarySteps > 0 && started == nil:
		out.Reason = "rollout_unavailable"
	case promoted != nil && promoted.After(*completed):
		out.Reason = "traffic_changed_since_rollout"
	}
	if out.Reason != "" {
		return out
	}
	if started == nil {
		started = completed // An immediate rollout has one recorded boundary.
	}
	if completed.Before(*started) || completed.After(until) {
		out.Reason = "rollout_unavailable"
		return out
	}
	beforeEnd, _ := api.DebugRouteRolloutWindowBounds(*started, *completed)
	beforeStart := beforeEnd.Add(-api.AppHealthMetricsWindow)
	if beforeStart.Before(until.Add(-api.DebugRouteRolloutLookback)) {
		out.Reason = "rollout_outside_lookback"
		return out
	}
	start, end := started.UTC(), completed.UTC()
	out.StartedAt, out.CompletedAt, out.DeploymentID = &start, &end, id

	return out
}

func readDebugRouteRolloutWindow(ctx context.Context, tx pgx.Tx, accountID string, evidence api.DebugRouteRecoveryEvidence, start, end time.Time) (*api.DebugRouteRolloutWindow, string) {
	gaps, err := pgRequestAnalyticsCoverageGaps(ctx, tx, evidence.AppID, start, end, false)
	if err != nil {
		return nil, "comparison_unavailable"
	}
	if len(gaps) > 0 {
		return nil, "telemetry_incomplete"
	}
	return readDebugRouteAttributedWindow(ctx, tx, accountID, evidence, start, end)
}

func readDebugRouteAttributedWindow(ctx context.Context, tx pgx.Tx, accountID string, evidence api.DebugRouteRecoveryEvidence, start, end time.Time) (*api.DebugRouteRolloutWindow, string) {
	out := &api.DebugRouteRolloutWindow{WindowStart: start, WindowEnd: end}
	var releases int
	var unattributed bool
	if err := tx.QueryRow(ctx, debugRouteRolloutWindowSQL, accountID, evidence.AppID, evidence.Scope, evidence.Route.Method,
		evidence.Route.Method+" "+evidence.Route.Path, start, end).Scan(
		&out.RequestCount, &out.ServerErrors, &releases, &out.DeploymentID, &unattributed); err != nil {
		return nil, "comparison_unavailable"
	}
	switch {
	case unattributed:
		return nil, "route_attribution_incomplete"
	case releases > 1:
		return nil, "split_traffic"
	}
	return out, ""
}

// Compare all attributable traffic in this scope, including retired releases.
// Selecting only the expected release would hide split traffic.
const debugRouteRolloutWindowSQL = `
 SELECT COALESCE(SUM(t.count::bigint) FILTER (WHERE t.route=$5),0)::bigint,
        COALESCE(SUM(t.count::bigint) FILTER (WHERE t.route=$5 AND t.status BETWEEN 500 AND 599),0)::bigint,
        COUNT(DISTINCT d.id) FILTER (WHERE t.route=$5),
        COALESCE(MIN(d.id::text) FILTER (WHERE t.route=$5),''),
        COALESCE(BOOL_OR(t.route<>$5 OR d.id IS NULL),false)
 FROM request_telemetry t
 LEFT JOIN deployments d ON d.id=t.deployment_id AND d.app_id=t.app_id
 WHERE t.account_id=$1::text::uuid AND t.app_id=$2::text::uuid AND (d.scope=$3 OR d.id IS NULL)
   AND t.method=$4 AND t.route IN ($5,'__route_other__','')
   AND t.received_at >= $6 AND t.received_at < $7
   AND NOT t.platform_refusal AND NOT t.deployment_pinned`
