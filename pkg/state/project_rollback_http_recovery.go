package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
)

const projectRollbackRecoveryWindow = 30 * time.Minute

const projectRollbackServingGateway = `n.active AND n.role IN ('compute-only', 'compute-node')
	AND nullif(btrim(n.gateway_target_url), '') IS NOT NULL`

// Keep waiting for gateways that are temporarily unavailable. Retired gateways
// leave the barrier, and newly serving gateways have to acknowledge the route.
const projectRollbackPendingGateways = `ARRAY(
	SELECT n.name FROM compute_nodes n
	WHERE n.lifecycle <> 'retired'
	  AND (n.name = ANY(r.expected_gateways) OR (` + projectRollbackServingGateway + `))
	ORDER BY n.name
)`

// A non-null boot map keeps the process fence when a progressive rollback reaches 100%.
const projectRollbackUsesBootAcks = `(r.target_percent IS NOT NULL OR r.gateway_boot_acks IS NOT NULL)`
const projectRollbackTracksRoster = `(r.gateways_applied_at IS NULL OR r.target_percent > 0 OR r.gateway_boot_acks IS NOT NULL AND r.target_percent IS NULL)`

const projectRollbackValidGatewayAcks = `(CASE WHEN NOT ` + projectRollbackUsesBootAcks + ` THEN r.acknowledged_gateways ELSE ARRAY(
	SELECT g FROM unnest(r.acknowledged_gateways) AS g
	JOIN gateway_traffic_runtime_observations o ON o.node_name=g
	WHERE r.gateway_boot_acks->>g = o.boot_id::text AND o.progressive_rollback_boot=o.boot_id
) END)`

// An applied timestamp is only usable while the acknowledgements of every
// expected gateway still belong to their current processes.
const projectRollbackFinalAppliedAt = `CASE WHEN r.gateway_boot_acks IS NULL OR (
    cardinality(` + projectRollbackPendingGateways + `)>0 AND ` + projectRollbackPendingGateways + ` <@ ` + projectRollbackValidGatewayAcks + `
) THEN r.gateways_applied_at END`

// A later serving period of the same deployment is a different cutover.
// Service-mode cutovers use the handoff's checked rollback ID through drain.
const projectRollbackRouteCurrent = `
	EXISTS (
		SELECT 1 FROM deployments d
		WHERE d.id = r.target_id AND d.app_id = r.app_id AND d.deleted_at IS NULL
		  AND d.status = 'live' AND d.traffic_percent = 100
		  AND (CASE WHEN r.service THEN
		         d.service_rollout_handoff #>> '{bindings_check,request_id}' = r.rollback_id::text
		         AND d.service_rollout_handoff ->> 'action' = 'promote'
		       ELSE d.rollout_completed_at = r.routing_committed_at END)
		  AND NOT EXISTS (
		      SELECT 1 FROM deployments other WHERE other.app_id = r.app_id
		        AND other.scope IN ('default', 'production', '') AND other.id <> d.id
		        AND other.deleted_at IS NULL AND other.status = 'live' AND other.traffic_percent > 0)
	)`

const progressiveRollbackRouteCurrent = `
	EXISTS (
		SELECT 1 FROM deployment_rollback_operations op JOIN deployments d ON d.id=r.target_id
		JOIN deployments prior ON prior.id=r.predecessor_id
		WHERE op.id=r.rollback_id AND op.app_id=r.app_id AND op.target_deployment_id=d.id
		  AND op.current_deployment_id=prior.id AND op.scope='default'
		  AND d.app_id=r.app_id AND prior.app_id=r.app_id
		  AND d.scope IN ('default','production','') AND prior.scope IN ('default','production','')
		  AND d.deleted_at IS NULL AND d.canary_step_started_at=r.routing_committed_at
		  AND d.traffic_percent=r.target_percent AND prior.traffic_percent=100-r.target_percent
		  AND prior.deleted_at IS NULL AND prior.status='live'
		  AND (greatest(d.promoted_at,d.rollout_completed_at,prior.promoted_at,prior.rollout_completed_at)>r.routing_committed_at) IS NOT TRUE
		  AND (CASE WHEN r.target_percent=0 THEN op.status='failed'
		       ELSE op.status IN ('ready','blocked') AND d.status='live' AND d.rollout_state='pending' END)
		  AND NOT EXISTS (SELECT 1 FROM deployments other
		      WHERE other.app_id=r.app_id AND other.scope IN ('default','production','')
		        AND other.id NOT IN (d.id,prior.id) AND other.deleted_at IS NULL AND other.status='live' AND other.traffic_percent>0)
	)`

const rollbackHTTPRouteCurrent = `(CASE WHEN r.target_percent IS NULL THEN ` + projectRollbackRouteCurrent + `
	ELSE ` + progressiveRollbackRouteCurrent + ` END)`

type ProjectRollbackHTTPRecoveryStore interface {
	ProjectRollbackHTTPRecovery(context.Context, string) (map[string]api.ProjectRollbackTraffic, error)
	ReplayProjectRollbackRoutes(context.Context) error
}

// ProjectRollbackHealthStore reads a route only while it still belongs to the
// same serving period. Passive recovery evidence can outlive that period.
type ProjectRollbackHealthStore interface {
	ProjectRollbackHealthRoute(context.Context, string, string) (api.ProjectRollbackTraffic, error)
}

func (s *PgStore) ProjectRollbackHealthRoute(ctx context.Context, operation, attempt string) (api.ProjectRollbackTraffic, error) {
	var route api.ProjectRollbackTraffic
	var expired bool
	err := s.pool.QueryRow(ctx, `
		SELECT r.generation, r.routing_committed_at, r.gateways_applied_at, r.expires_at <= clock_timestamp()
		FROM project_rollback_http_recovery r WHERE r.operation_id = $1 AND r.rollback_id = $2
		  AND r.generation IS NOT NULL AND `+projectRollbackRouteCurrent, operation, attempt).
		Scan(&route.RouteGeneration, &route.RoutingCommittedAt, &route.GatewaysAppliedAt, &expired)
	if err != nil {
		return route, mapErr(err)
	}
	// A resume may happen after passive observations stopped. Requeue the
	// same generation if its gateway barrier still needs acknowledgements.
	if expired && route.GatewaysAppliedAt == nil {
		_, err = s.pool.Exec(ctx, `
			UPDATE project_rollback_http_recovery r
			SET next_notify_at = clock_timestamp(),
			    expires_at = clock_timestamp() + $3::double precision * interval '1 second'
			WHERE r.operation_id = $1 AND r.rollback_id = $2 AND r.gateways_applied_at IS NULL
			  AND r.expires_at <= clock_timestamp() AND `+projectRollbackRouteCurrent, operation, attempt, projectRollbackRecoveryWindow.Seconds())
	}
	return route, err
}

func startProjectRollbackHTTPRecovery(ctx context.Context, tx pgx.Tx, id string) error {
	var route db.DeploymentRouteChangedPayload
	err := tx.QueryRow(ctx, `
		UPDATE project_rollback_http_recovery r
		SET generation = nextval('deployment_route_generation_seq'),
		    target_percent = NULL, predecessor_id = NULL,
		    gateway_boot_acks = CASE WHEN r.target_percent > 0 THEN '{}'::jsonb END,
		    acknowledged_gateways = '{}', gateways_applied_at = NULL,
		    routing_committed_at = CASE WHEN r.service THEN clock_timestamp() ELSE d.rollout_completed_at END,
		    expected_gateways = ARRAY(SELECT n.name FROM compute_nodes n
		        WHERE `+projectRollbackServingGateway+` ORDER BY n.name),
		    next_notify_at = clock_timestamp() + interval '10 seconds',
		    expires_at = clock_timestamp() + $2::double precision * interval '1 second'
		FROM deployments d WHERE r.rollback_id = $1 AND (r.generation IS NULL OR r.target_percent > 0) AND d.id = r.target_id
		RETURNING r.app_id::text, r.target_id::text, r.generation`, id, projectRollbackRecoveryWindow.Seconds()).
		Scan(&route.AppID, &route.DeploymentID, &route.Generation)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return notifyRollbackHTTPRoute(ctx, tx, route)
}

func notifyRollbackHTTPRoute(ctx context.Context, tx pgx.Tx, route db.DeploymentRouteChangedPayload) error {
	body, err := json.Marshal(route)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `SELECT pg_notify($1, $2)`, db.NotifyProjectRollbackRouteChanged, string(body))
	return err
}

// Replay the same generation after missed notifications or a gateway restart.
// Both scheduling and publishing commit together.
func (s *PgStore) ReplayProjectRollbackRoutes(ctx context.Context) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	// An ACK can commit while this batch is being selected. Reconcile from a
	// fresh statement snapshot once the selected receipts are locked.
	rows, err := tx.Query(ctx, `
		SELECT generation FROM project_rollback_http_recovery
		WHERE next_notify_at <= clock_timestamp() AND generation IS NOT NULL
		ORDER BY next_notify_at, generation LIMIT $1 FOR UPDATE SKIP LOCKED`, api.ServiceBindingCheckBatchSize)
	if err != nil {
		return err
	}
	generations, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil || len(generations) == 0 {
		return err
	}

	_, err = tx.Exec(ctx, `
		WITH due AS (
			SELECT r.generation,
			       r.expires_at > clock_timestamp() AND `+rollbackHTTPRouteCurrent+` AS watching
			FROM project_rollback_http_recovery r
			WHERE r.generation = ANY($1::bigint[])
		), pending AS (
			SELECT r.generation, `+projectRollbackPendingGateways+` AS gateways,
			       `+projectRollbackValidGatewayAcks+` AS valid_acks
			FROM project_rollback_http_recovery r JOIN due USING (generation)
			WHERE due.watching AND `+projectRollbackTracksRoster+`
		), scheduled AS (
			UPDATE project_rollback_http_recovery r
			SET next_notify_at = CASE WHEN due.watching AND (r.target_percent IS DISTINCT FROM 0 OR r.gateways_applied_at IS NULL)
			                          THEN clock_timestamp() + interval '10 seconds' END,
			    expected_gateways = coalesce(pending.gateways, r.expected_gateways),
			    acknowledged_gateways = CASE WHEN pending.gateways IS NULL THEN r.acknowledged_gateways
			        ELSE ARRAY(SELECT g FROM unnest(pending.valid_acks) AS g WHERE g = ANY(pending.gateways)) END,
			    gateways_applied_at = CASE WHEN pending.gateways IS NULL THEN r.gateways_applied_at
			        WHEN cardinality(pending.gateways) > 0 AND pending.gateways <@ pending.valid_acks
			        THEN coalesce(r.gateways_applied_at, clock_timestamp()) END
			FROM due LEFT JOIN pending USING (generation) WHERE r.generation = due.generation
			RETURNING r.app_id, r.target_id, r.generation, r.next_notify_at, r.predecessor_id, r.target_percent, r.gateways_applied_at,
			          r.gateway_boot_acks IS NOT NULL AS boot_fenced
		)
		SELECT pg_notify($2, jsonb_strip_nulls(jsonb_build_object(
		    'app_id', app_id, 'deployment_id', target_id, 'generation', generation,
		    'predecessor_id', predecessor_id, 'target_percent', target_percent))::text)
		FROM scheduled WHERE next_notify_at IS NOT NULL AND (target_percent IS NULL AND NOT boot_fenced OR gateways_applied_at IS NULL)`,
		generations, db.NotifyProjectRollbackRouteChanged)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AcknowledgeProjectRollbackHTTPRoute is called after the gateway has installed
// the exact target in its routing caches. Old notification-only ACKs cannot
// advance this receipt.
func (s *PgStore) AcknowledgeProjectRollbackHTTPRoute(ctx context.Context, route db.DeploymentRouteChangedPayload, node string) (time.Time, error) {
	expires, _, err := s.acknowledgeProjectRollbackHTTPRoute(ctx, route, node, "")
	return expires, err
}

// AcknowledgeProjectRollbackRouteForBoot records installation by a specific gateway process.
// Its boolean indicates whether the gateway should watch for a successful response.
func (s *PgStore) AcknowledgeProjectRollbackRouteForBoot(ctx context.Context, route db.DeploymentRouteChangedPayload, epoch GatewayTrafficEpoch) (time.Time, bool, error) {
	if epoch.BootID == "" || epoch.NodeName == "" {
		return time.Time{}, false, ErrInvalidArgument
	}
	return s.acknowledgeProjectRollbackHTTPRoute(ctx, route, epoch.NodeName, epoch.BootID)
}

func (s *PgStore) acknowledgeProjectRollbackHTTPRoute(ctx context.Context, route db.DeploymentRouteChangedPayload, node, boot string) (time.Time, bool, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return time.Time{}, false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	// Take the receipt lock before reading the roster. A statement that waits
	// here can otherwise see a newer receipt alongside an older roster snapshot.
	var rollbackID string
	err = tx.QueryRow(ctx, `
		SELECT rollback_id::text FROM project_rollback_http_recovery
		WHERE generation = $1 AND app_id = $2 AND target_id = $3
		  AND target_percent IS NOT DISTINCT FROM $4::integer
		  AND predecessor_id IS NOT DISTINCT FROM nullif($5,'')::uuid
		  AND first_success_at IS NULL AND expires_at > clock_timestamp()
		FOR UPDATE`, route.Generation, route.AppID, route.DeploymentID, route.TargetPercent, route.PredecessorID).Scan(&rollbackID)
	if err != nil {
		return time.Time{}, false, mapErr(err)
	}

	var expires time.Time
	var watchResponses bool
	err = tx.QueryRow(ctx, `
		WITH matched AS (
			SELECT r.rollback_id, `+projectRollbackValidGatewayAcks+` AS valid_acks,
			       CASE WHEN `+projectRollbackTracksRoster+` THEN `+projectRollbackPendingGateways+`
			            ELSE r.expected_gateways END AS expected
			FROM project_rollback_http_recovery r
			WHERE r.rollback_id = $1
			  AND EXISTS (SELECT 1 FROM compute_nodes WHERE name = $2 AND lifecycle <> 'retired')
			  AND NOT EXISTS (SELECT 1 FROM compute_node_db_logins WHERE login = session_user AND node_name <> $2)
			  AND (NOT `+projectRollbackUsesBootAcks+` OR EXISTS (
			          SELECT FROM gateway_traffic_runtime_observations o WHERE o.node_name=$2
			            AND o.boot_id=nullif($3,'')::uuid AND o.progressive_rollback_boot=o.boot_id))
			  AND r.expires_at > clock_timestamp() AND `+rollbackHTTPRouteCurrent+`
		), accepted AS (
			SELECT rollback_id, expected, valid_acks, ARRAY(
				SELECT g FROM unnest(expected) AS g WHERE g = $2 OR g = ANY(valid_acks)
			) AS acknowledged
			FROM matched WHERE $2 = ANY(expected)
		)
		UPDATE project_rollback_http_recovery r
		SET expected_gateways = accepted.expected, acknowledged_gateways = accepted.acknowledged,
		    gateway_boot_acks = CASE WHEN `+projectRollbackUsesBootAcks+` THEN
		        coalesce(r.gateway_boot_acks, '{}'::jsonb) || jsonb_build_object($2::text, $3::text) END,
		    gateways_applied_at = CASE WHEN accepted.expected <@ accepted.acknowledged
		        THEN CASE WHEN accepted.expected <@ accepted.valid_acks
		             THEN coalesce(r.gateways_applied_at, clock_timestamp()) ELSE clock_timestamp() END END
		FROM accepted WHERE r.rollback_id = accepted.rollback_id
		RETURNING r.expires_at, NOT `+projectRollbackUsesBootAcks+``, rollbackID, node, boot).Scan(&expires, &watchResponses)
	if err != nil {
		return time.Time{}, false, mapErr(err)
	}
	return expires, watchResponses, mapErr(tx.Commit(ctx))
}

func (s *PgStore) RecordProjectRollbackHTTPResponse(ctx context.Context, route db.DeploymentRouteChangedPayload, node string, startedAt, succeededAt time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE project_rollback_http_recovery r
		SET first_success_at = coalesce(r.first_success_at, least($6, clock_timestamp())), next_notify_at = NULL
		WHERE r.generation = $1 AND r.app_id = $2 AND r.target_id = $3
		  AND r.target_percent IS NULL
		  AND r.gateway_boot_acks IS NULL AND $4 = ANY(r.acknowledged_gateways)
		  AND NOT EXISTS (SELECT 1 FROM compute_node_db_logins WHERE login = session_user AND node_name <> $4)
		  AND r.gateways_applied_at <= $5 AND $5 <= $6
		  AND $6 <= clock_timestamp() + interval '5 seconds' AND $6 <= r.expires_at
		  AND r.expires_at > clock_timestamp()
		  AND `+projectRollbackRouteCurrent, route.Generation, route.AppID, route.DeploymentID, node, startedAt, succeededAt)
	return tag.RowsAffected() != 0, err
}

func (s *PgStore) ProjectRollbackHTTPRecovery(ctx context.Context, id string) (map[string]api.ProjectRollbackTraffic, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT r.rollback_id::text, r.generation, r.routing_committed_at,
		       r.gateways_applied_at, r.first_success_at,
		       CASE
		         WHEN r.first_success_at IS NOT NULL THEN 'verified'
		         WHEN r.routing_committed_at IS NULL THEN 'awaiting_cutover'
		         WHEN r.expires_at <= clock_timestamp() THEN 'expired'
		         WHEN NOT `+projectRollbackRouteCurrent+` THEN 'superseded'
		         WHEN r.gateways_applied_at IS NULL THEN 'awaiting_gateways'
		         ELSE 'awaiting_traffic'
		       END
		FROM project_rollback_http_recovery r WHERE r.operation_id = $1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]api.ProjectRollbackTraffic)
	for rows.Next() {
		var child string
		var t api.ProjectRollbackTraffic
		if err := rows.Scan(&child, &t.RouteGeneration, &t.RoutingCommittedAt, &t.GatewaysAppliedAt, &t.FirstSuccessAt, &t.Status); err != nil {
			return nil, err
		}
		out[child] = t
	}
	return out, rows.Err()
}

var _ ProjectRollbackHTTPRecoveryStore = (*PgStore)(nil)

var _ ProjectRollbackHealthStore = (*PgStore)(nil)
