package state

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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
	if window.servingPeriodUnconfirmed || duration <= api.AppHealthMetricsWindow && !window.servingPeriodConfirmed(out.WindowStart) {
		out.Reason = "serving_period_unconfirmed"
		return out, nil
	}
	if duration > api.AppHealthMetricsWindow {
		if err := checkExtendedRouteRecoveryWindow(ctx, tx, accountID, &out); err != nil || out.Reason != "" {
			return out, err
		}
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
	var instances []string
	err = tx.QueryRow(ctx, debugRouteRecoveryEvidenceSQL, accountID, appID, out.ServingDeploymentIDs,
		route.Method, route.Method+" "+route.Path, out.WindowStart, out.WindowEnd, api.DebugRouteFailureSampleLimit, opts.CompareSuccess, opts.IncludeRuntime).Scan(
		&requests, &serverErrors, &unattributed, &example.RequestID, &example.DeploymentID, &example.Status, &receivedAt, &samples, &success, &instances)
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
	// Each optional read runs under its own savepoint with a server-side
	// deadline, so a failed or timed-out read cannot abort the transaction
	// and silently empty the other. Runtime events go first: the rollout
	// comparison spans several statements under one client deadline.
	if opts.IncludeRuntime && len(instances) > 0 && len(out.ServingDeploymentIDs) == 1 && len(out.FailureSamples) >= 3 {
		events, err := readRouteRuntimeEvents(ctx, tx, out, instances)
		out.RuntimeEvents = events
		out.RuntimeEventsUnavailable = err != nil
	}
	if opts.CompareRollout && serverErrors >= api.AppHealthMinServerErrors {
		comparisonCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		err := withOptionalRead(comparisonCtx, tx, 2*time.Second, func(child pgx.Tx) error {
			out.RolloutComparison = readDebugRouteRollout(comparisonCtx, child, accountID, out)
			return nil
		})
		if err != nil {
			out.RolloutComparison = &api.DebugRouteRolloutComparison{Reason: "comparison_unavailable"}
		}
	}
	return out, nil
}

// withOptionalRead runs read under a savepoint with a server-side statement
// timeout, then rolls the savepoint back. A failed read, or one cancelled by
// the server, leaves the enclosing read-only transaction usable.
func withOptionalRead(ctx context.Context, tx pgx.Tx, timeout time.Duration, read func(pgx.Tx) error) error {
	child, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = child.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := child.Exec(ctx, `select set_config('statement_timeout', $1, true)`, strconv.FormatInt(timeout.Milliseconds(), 10)); err != nil {
		return err
	}
	return read(child)
}

// errRuntimeEventsOverflow marks a result too large to report whole.
var errRuntimeEventsOverflow = errors.New("route runtime events exceed limit")

// Read only terminal signals for the same scoped release and sampled
// instances. Never return partial event lists: on any failure the caller
// marks runtime evidence unavailable rather than reporting no events.
func readRouteRuntimeEvents(ctx context.Context, tx pgx.Tx, out api.DebugRouteRecoveryEvidence, instances []string) ([]api.DebugRouteRuntimeEvent, error) {
	// The server deadline fires first and leaves the connection usable;
	// the client deadline is only a backstop.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// There is at most one terminal transition per sampled instance. Allow
	// one successful control and fetch one more to detect overflow.
	const maxEvents = api.DebugRouteFailureSampleLimit + 1
	var result []api.DebugRouteRuntimeEvent
	err := withOptionalRead(ctx, tx, time.Second, func(child pgx.Tx) error {
		// Malformed sizes read as 0 instead of failing the whole read.
		rows, err := child.Query(ctx, `
		SELECT at, kind, data->>'app_id', data->>'deployment_id', data->>'instance_id',
		       CASE WHEN data->>'peak_mb' ~ '^[0-9]{1,9}$' THEN (data->>'peak_mb')::int ELSE 0 END,
		       CASE WHEN data->>'plan_mb' ~ '^[0-9]{1,9}$' THEN (data->>'plan_mb')::int ELSE 0 END
		FROM events
		WHERE kind IN ('instances.workload_oom_failed','instances.liveness_failed')
		  AND at >= $1 AND at < $2
		  AND data->>'app_id' = $3 AND data->>'deployment_id' = $4
		  AND data->>'instance_id' = ANY($5::text[])
		  AND NOT COALESCE(lower(data->>'deployment_failed') IN ('true','t','1','yes','on','y'), false)
		ORDER BY at DESC, id DESC LIMIT $6`,
			out.WindowStart, out.WindowEnd, out.AppID, out.ServingDeploymentIDs[0], instances, maxEvents+1)
		if err != nil {
			return err
		}
		result, err = pgx.CollectRows(rows, pgx.RowToStructByPos[api.DebugRouteRuntimeEvent])
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read route runtime events: %w", err)
	}
	if len(result) > maxEvents {
		return nil, errRuntimeEventsOverflow
	}
	return result, nil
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
	servingSince             time.Time
	servingPeriodUnconfirmed bool
}

func (window debugRouteWindow) servingPeriodConfirmed(start time.Time) bool {
	return !window.servingPeriodUnconfirmed && !window.servingSince.After(start)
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
		if d.DeletedAt != nil {
			continue
		}
		if since, confirmed := d.ServiceRolloutHandoff.PromotionServingSince(d.TrafficPercent); !confirmed {
			out.servingPeriodUnconfirmed = true
		} else if since.After(out.servingSince) {
			out.servingSince = since
		}
		if d.TrafficPercent == 100 {
			// Full traffic can begin at rollout completion or a later promotion.
			for _, boundary := range []*time.Time{d.RolloutCompletedAt, d.PromotedAt} {
				if boundary != nil && boundary.After(out.servingSince) {
					out.servingSince = *boundary
				}
			}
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
 SELECT id, deployment_id, route, status, count, received_at, cold_boot, CASE WHEN $10::boolean THEN instance_id END AS instance_id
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
 SELECT id, deployment_id, status, received_at, cold_boot, instance_id FROM observed
 WHERE route = $5 AND status BETWEEN 500 AND 599 AND count = 1
 ORDER BY received_at DESC, id DESC LIMIT $8::integer
), successful AS (
 SELECT s.id, s.deployment_id, s.status, s.received_at, s.instance_id, f.id AS failed_id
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
           'deployment_id', deployment_id, 'status', status, 'received_at', received_at) FROM successful),
       ARRAY(SELECT instance_id FROM sampled WHERE instance_id <> ''
             UNION SELECT instance_id FROM successful WHERE instance_id <> '')
FROM counts LEFT JOIN example ON true`
