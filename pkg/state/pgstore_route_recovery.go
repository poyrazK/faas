package state

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type DebugRouteRecoveryReader interface {
	ReadDebugRouteRecovery(ctx context.Context, accountID, appID, scope string, route api.DebugRouteSelector, until time.Time, opts api.DebugRouteRecoveryOptions) (api.DebugRouteRecoveryEvidence, error)
}

// ReadDebugRouteRecovery pins scope, serving releases, telemetry coverage,
// counts, and the retained failures to the same database snapshot.
func (s *PgStore) ReadDebugRouteRecovery(ctx context.Context, accountID, appID, scope string, route api.DebugRouteSelector, until time.Time, opts api.DebugRouteRecoveryOptions) (api.DebugRouteRecoveryEvidence, error) {
	duration := api.AppHealthMetricsWindow
	if opts.WindowMinutes != 0 {
		if !api.ValidDebugRouteRecoveryWindowMinutes(opts.WindowMinutes) {
			return api.DebugRouteRecoveryEvidence{}, ErrInvalidArgument
		}
		duration = time.Duration(opts.WindowMinutes) * time.Minute
	}
	out := api.DebugRouteRecoveryEvidence{AppID: appID, Scope: scope, Route: route, WindowEnd: until,
		WindowStart: until.Add(-duration), ServingDeploymentIDs: []string{}, Coverage: "unavailable"}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	window, err := readDebugRouteWindow(ctx, tx, accountID, appID, scope, out.WindowStart, out.WindowEnd)
	if err != nil {
		return out, err
	}
	out.ProjectID, out.EnvironmentID = window.projectID, window.environmentID
	out.ServingDeploymentIDs, out.Reason = window.serving, window.reason
	if out.Reason != "" {
		return out, nil
	}
	if window.servingPeriodUnconfirmed {
		out.Reason = "serving_period_unconfirmed"
		return out, nil
	}
	if duration > api.AppHealthMetricsWindow {
		if err := checkExtendedRouteRecoveryWindow(ctx, tx, accountID, &out); err != nil || out.Reason != "" {
			return out, err
		}
	} else if len(out.ServingDeploymentIDs) == 1 && window.fullTrafficSince.After(out.WindowStart) {
		out.Reason = "serving_period_unconfirmed"
		return out, nil
	}
	if opts.Signal == "latency" {
		err := readDebugRouteLatencyRecovery(ctx, tx, accountID, opts.StartupGroup, &out)
		return out, err
	}

	var requests, serverErrors int64
	var unattributed bool
	var example api.DebugRouteRecoveryExample
	var receivedAt *time.Time
	var samples, success []byte
	err = tx.QueryRow(ctx, debugRouteRecoveryEvidenceSQL, accountID, appID, out.ServingDeploymentIDs,
		route.Method, route.Method+" "+route.Path, out.WindowStart, out.WindowEnd, api.DebugRouteFailureSampleLimit, opts.CompareSuccess).Scan(
		&requests, &serverErrors, &unattributed, &example.RequestID, &example.DeploymentID, &example.Status, &receivedAt, &samples, &success)
	if err != nil {
		return out, fmt.Errorf("read route recovery telemetry: %w", err)
	}
	if unattributed {
		out.Reason = "route_attribution_incomplete"
		return out, nil
	}
	if err := json.Unmarshal(samples, &out.FailureSamples); err != nil {
		return out, fmt.Errorf("decode route failure samples: %w", err)
	}
	if len(success) > 0 {
		if err := json.Unmarshal(success, &out.SuccessfulSample); err != nil {
			return out, fmt.Errorf("decode successful route sample: %w", err)
		}
	}
	out.Coverage, out.RequestCount, out.ServerErrors = "observed_only", requests, serverErrors
	if receivedAt != nil {
		example.ReceivedAt = receivedAt.UTC()
		out.Example = &example
	}
	if opts.CompareRollout && serverErrors >= api.AppHealthMinServerErrors {
		comparisonCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		out.RolloutComparison = readDebugRouteRollout(comparisonCtx, tx, accountID, out)
	}
	return out, nil
}

// Extended evidence must fit the current full-traffic period. The promotion
// stamp also covers a deployment that returned to 100% after a manual split.
func checkExtendedRouteRecoveryWindow(ctx context.Context, tx pgx.Tx, accountID string, out *api.DebugRouteRecoveryEvidence) error {
	if len(out.ServingDeploymentIDs) != 1 {
		out.Reason = "split_traffic"
		return nil
	}
	id := out.ServingDeploymentIDs[0]
	var since *time.Time
	var handoff ServiceRolloutHandoff
	err := tx.QueryRow(ctx, `SELECT GREATEST(rollout_completed_at, promoted_at), COALESCE(service_rollout_handoff,'{}'::jsonb)
		FROM deployments WHERE id=$1::text::uuid AND app_id=$2::text::uuid AND scope=$3 AND deleted_at IS NULL
		AND traffic_percent=100 AND rollout_state='complete' AND (canary_total_steps=0 OR canary_step >= canary_total_steps)`,
		id, out.AppID, out.Scope).Scan(&since, &handoff)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read serving period for extended route recovery: %w", err)
	}
	if since == nil || since.IsZero() || since.After(out.WindowStart) ||
		(handoff.Action != "" && (handoff.Action != ServiceRolloutActionPromote || handoff.Phase != ServiceRolloutPhaseComplete ||
			handoff.CompletedAt == nil || handoff.CompletedAt.IsZero() || handoff.CompletedAt.After(out.WindowStart) || len(handoff.MissingGateways) != 0)) {
		out.Reason = "serving_period_unconfirmed"
		return nil
	}
	observed, reason := readDebugRouteAttributedWindow(ctx, tx, accountID, *out, out.WindowStart, out.WindowEnd)
	out.Reason = reason
	if observed != nil && observed.DeploymentID != "" && observed.DeploymentID != id {
		out.Reason = "serving_release_mismatch"
	}
	return nil
}

type debugRouteWindow struct {
	projectID, environmentID string
	serving                  []string
	reason                   string
	fullTrafficSince         time.Time
	servingPeriodUnconfirmed bool
}

func readDebugRouteWindow(ctx context.Context, tx pgx.Tx, accountID, appID, scope string, start, end time.Time) (debugRouteWindow, error) {
	out := debugRouteWindow{serving: []string{}}
	if scope == api.DefaultEnvScope {
		var owned bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM apps WHERE id=$1::text::uuid AND account_id=$2::text::uuid AND status<>'deleted')", appID, accountID).Scan(&owned); err != nil {
			return out, err
		}
		if !owned {
			return out, ErrNotFound
		}
	} else {
		identity, err := sqlc.New().ReadEnvironmentBudgetIdentity(ctx, tx, sqlc.ReadEnvironmentBudgetIdentityParams{
			AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), Scope: scope,
		})
		if err != nil {
			return out, err
		}
		out.projectID, out.environmentID = identity.ProjectID, identity.EnvironmentID
	}
	deployments, err := readLiveDeployments(ctx, tx, appID)
	if err != nil {
		return out, err
	}
	out.servingPeriodUnconfirmed = ServiceAbortPending(deployments, scope)
	for _, d := range deployments {
		if cmp.Or(d.Scope, api.DefaultEnvScope) != scope || d.TrafficPercent <= 0 {
			continue
		}
		out.serving = append(out.serving, d.ID)
		if d.TrafficPercent != 100 || d.DeletedAt != nil {
			continue
		}
		handoff := d.ServiceRolloutHandoff
		if handoff.Action == ServiceRolloutActionPromote {
			if handoff.Phase != ServiceRolloutPhaseComplete || handoff.CompletedAt == nil || handoff.CompletedAt.IsZero() || len(handoff.MissingGateways) != 0 {
				out.servingPeriodUnconfirmed = true
			} else {
				out.fullTrafficSince = *handoff.CompletedAt
			}
		}
		// A return to full traffic can start a new serving period.
		if d.PromotedAt != nil && (d.RolloutCompletedAt == nil || d.PromotedAt.After(*d.RolloutCompletedAt)) && d.PromotedAt.After(out.fullTrafficSince) {
			out.fullTrafficSince = *d.PromotedAt
		}
	}
	if len(out.serving) == 0 || len(out.serving) > api.AppHealthMetricsDeploymentLimit {
		out.reason = "serving_releases_unavailable"
		return out, nil
	}
	gaps, err := pgRequestAnalyticsCoverageGaps(ctx, tx, appID, start, end, false)
	if err != nil {
		return out, err
	}
	if len(gaps) > 0 {
		out.reason = "telemetry_incomplete"
	}
	return out, nil
}

// Count the same exact, weighted population as the route guard. Reserved
// route buckets can hide successes or failures, so they invalidate coverage
// for the selected method. A pattern sample must represent one request.
const debugRouteRecoveryEvidenceSQL = `
WITH observed AS MATERIALIZED (
 SELECT id, deployment_id, route, status, count, received_at, cold_boot
 FROM request_telemetry
 WHERE account_id = $1::text::uuid AND app_id = $2::text::uuid
   AND deployment_id = ANY($3::text[]::uuid[])
   AND method = $4 AND route IN ($5, '__route_other__', '')
   AND received_at >= $6 AND received_at < $7
   AND NOT platform_refusal AND NOT deployment_pinned
), counts AS (
 SELECT COALESCE(SUM(count::bigint) FILTER (WHERE route = $5), 0)::bigint AS requests,
        COALESCE(SUM(count::bigint) FILTER (WHERE route = $5 AND status BETWEEN 500 AND 599), 0)::bigint AS errors,
        COALESCE(BOOL_OR(route <> $5), false) AS unattributed
 FROM observed
), example AS (
 SELECT id, deployment_id, status, received_at FROM observed
 WHERE route = $5 AND status BETWEEN 500 AND 599
 ORDER BY received_at DESC, id DESC LIMIT 1
), sampled AS (
 SELECT id, deployment_id, status, received_at, cold_boot FROM observed
 WHERE route = $5 AND status BETWEEN 500 AND 599 AND count = 1
 ORDER BY received_at DESC, id DESC LIMIT $8::integer
), successful AS (
 SELECT s.id, s.deployment_id, s.status, s.received_at, f.id AS failed_id
 FROM (SELECT * FROM sampled ORDER BY received_at DESC, id DESC LIMIT 1) f
 JOIN observed s ON s.deployment_id = f.deployment_id
 WHERE $9::boolean AND s.route = $5 AND s.status BETWEEN 200 AND 299 AND s.count = 1
 ORDER BY (s.cold_boot IS DISTINCT FROM f.cold_boot),
          ABS(EXTRACT(EPOCH FROM s.received_at - f.received_at)), s.received_at DESC, s.id DESC LIMIT 1
)
SELECT requests, errors, unattributed, COALESCE(id::text, ''), COALESCE(deployment_id::text, ''),
       COALESCE(status, 0), received_at,
       (SELECT COALESCE(jsonb_agg(jsonb_build_object(
           'request_id', id, 'deployment_id', deployment_id, 'status', status, 'received_at', received_at
        ) ORDER BY received_at DESC, id DESC), '[]'::jsonb) FROM sampled),
       (SELECT jsonb_build_object('failure_request_id', failed_id, 'request_id', id,
           'deployment_id', deployment_id, 'status', status, 'received_at', received_at) FROM successful)
FROM counts LEFT JOIN example ON true`
