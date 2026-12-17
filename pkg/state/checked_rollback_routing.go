package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrProgressiveRollbackGatewaysUnavailable = errors.New("state: serving gateways must support progressive rollback")

func lockProgressiveGatewayRoster(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended('gregale.progressive-gateway-roster.v1:' || 'compute_nodes'::regclass::oid::text, 0))`)
	return err
}

// Require a fresh report from the current boot of every serving gateway.
// Membership changes take the exclusive roster lock. Acquire the shared
// lock in its own statement so the membership read sees any commit it waited
// for. Report row locks also keep gateway boots stable through publication.
func checkProgressiveRollbackGateways(ctx context.Context, tx pgx.Tx) error {
	if err := lockProgressiveGatewayRoster(ctx, tx); err != nil {
		return err
	}
	var ready bool
	err := tx.QueryRow(ctx, `
		WITH serving AS MATERIALIZED (
			SELECT n.name FROM compute_nodes n WHERE `+projectRollbackServingGateway+`
		), capable AS MATERIALIZED (
			SELECT o.node_name FROM serving n JOIN gateway_traffic_runtime_observations o ON o.node_name=n.name
			WHERE o.progressive_rollback_boot=o.boot_id
			  AND o.reported_at BETWEEN clock_timestamp()-$1::double precision*interval '1 second' AND clock_timestamp()
			ORDER BY o.node_name FOR SHARE OF o
		)
		SELECT EXISTS (SELECT 1 FROM serving)
		   AND NOT EXISTS (SELECT name FROM serving EXCEPT SELECT node_name FROM capable)`,
		api.TrafficRuntimeObservationFreshness.Seconds()).Scan(&ready)
	if err != nil {
		return err
	}
	if !ready {
		return ErrProgressiveRollbackGatewaysUnavailable
	}
	return nil
}

func startProgressiveRollbackRouting(ctx context.Context, tx pgx.Tx, op api.RollbackOperation, percent int, committedAt time.Time) (*api.RollbackRouting, error) {
	route := db.DeploymentRouteChangedPayload{AppID: op.AppID, DeploymentID: op.TargetDeploymentID,
		PredecessorID: op.CurrentDeploymentID, TargetPercent: &percent}
	progress := &api.RollbackRouting{Status: "awaiting_gateways"}
	err := tx.QueryRow(ctx, `
		UPDATE project_rollback_http_recovery r
		SET generation=nextval('deployment_route_generation_seq'),target_percent=$2,predecessor_id=$3,
		    routing_committed_at=$4,acknowledged_gateways='{}',gateway_boot_acks='{}'::jsonb,
		    gateways_applied_at=NULL,first_success_at=NULL,
		    expected_gateways=ARRAY(SELECT n.name FROM compute_nodes n WHERE `+projectRollbackServingGateway+` ORDER BY n.name),
		    expires_at=clock_timestamp()+$5::double precision*interval '1 second',
		    next_notify_at=clock_timestamp()+interval '10 seconds'
		WHERE r.rollback_id=$1 AND r.operation_id IS NULL AND (r.generation IS NULL OR r.target_percent>0)
		RETURNING generation,cardinality(expected_gateways)`, op.ID, percent, op.CurrentDeploymentID,
		committedAt, projectRollbackRecoveryWindow.Seconds()).Scan(&route.Generation, &progress.ExpectedGateways)
	if err != nil {
		return nil, mapErr(err)
	}
	progress.Generation = route.Generation
	return progress, notifyRollbackHTTPRoute(ctx, tx, route)
}

// Before consuming or replacing a split, the writer locks this row so an
// acknowledgement cannot be attributed to a different routing generation.
func lockProgressiveRollbackRouting(ctx context.Context, tx pgx.Tx, id string, generation int64) error {
	var locked int64
	err := tx.QueryRow(ctx, `SELECT generation FROM project_rollback_http_recovery
		WHERE rollback_id=$1 AND generation=$2 AND target_percent IS NOT NULL FOR UPDATE`, id, generation).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCheckedRollbackChanged
	}
	return err
}

func readProgressiveRollbackRouting(ctx context.Context, q sqlc.DBTX, id string, generation int64) (*api.RollbackRouting, error) {
	out := &api.RollbackRouting{Generation: generation}
	err := q.QueryRow(ctx, `
		WITH route AS (
		    SELECT r.generation, r.gateways_applied_at, r.target_percent,
		           CASE WHEN r.target_percent=0 AND r.gateways_applied_at IS NOT NULL THEN r.acknowledged_gateways
		                ELSE `+projectRollbackValidGatewayAcks+` END AS acknowledged_gateways,
		           r.expires_at <= clock_timestamp() AS expired, `+rollbackHTTPRouteCurrent+` AS current,
		           CASE WHEN `+projectRollbackTracksRoster+` THEN `+projectRollbackPendingGateways+`
		                ELSE r.expected_gateways END AS expected
		    FROM project_rollback_http_recovery r WHERE r.rollback_id=$1 AND
		        (r.generation=nullif($2::bigint,0) OR ($2=0 AND r.generation IS NOT NULL AND r.target_percent IS NULL))
		), counts AS (
		    SELECT *, cardinality(expected) AS total,
		           (SELECT count(*) FROM unnest(expected) g WHERE g=ANY(acknowledged_gateways)) AS acknowledged
		    FROM route
		)
		SELECT generation,total, acknowledged,
		       CASE WHEN target_percent=0 AND gateways_applied_at IS NOT NULL THEN 'applied'
		            WHEN NOT current THEN 'superseded'
		            WHEN total>0 AND total=acknowledged AND gateways_applied_at IS NOT NULL THEN 'applied'
		            WHEN expired THEN 'expired' ELSE 'awaiting_gateways' END,
		       CASE WHEN total>0 AND total=acknowledged THEN gateways_applied_at END
		FROM counts`, id, generation).Scan(&out.Generation, &out.ExpectedGateways, &out.AcknowledgedGateways, &out.Status, &out.AppliedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// Refresh only the current generation. Historical stages already carry the
// acknowledgement timestamp that authorized their next shift.
func (s *PgStore) refreshRollbackRouting(ctx context.Context, op *api.RollbackOperation) error {
	stage := op.ActiveRollbackStage()
	if stage == nil && op.Restoration == nil {
		if op.Progressive && op.Status == "complete" && op.Routing == nil {
			full, err := readProgressiveRollbackRouting(ctx, s.pool, op.ID, 0)
			if !errors.Is(err, ErrNotFound) {
				op.Routing = full
				return err
			}
		}
		return nil
	}
	progress := &op.Restoration
	if stage != nil {
		progress = &stage.Routing
	}
	if *progress == nil {
		return nil
	}
	got, err := readProgressiveRollbackRouting(ctx, s.pool, op.ID, (*progress).Generation)
	if errors.Is(err, ErrNotFound) {
		return nil // The operation advanced between the receipt and progress reads.
	}
	if err != nil {
		return err
	}
	*progress = got
	if stage != nil && op.Status == "ready" && op.GuardRegressions && !stage.RegressionGuard.MatchesRouting(got) {
		stage.RegressionGuard = pendingRollbackRegressionGuard(got)
	}
	if op.Restoration != nil && got.Confirmed() && len(op.Stages) > 0 {
		op.Stages[len(op.Stages)-1].RestoredAt = got.AppliedAt
	}
	return nil
}
