package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ CheckedRollbackStore = (*PgStore)(nil)

func (s *PgStore) GetCheckedRollback(ctx context.Context, acct, app, id string) (api.RollbackOperation, error) {
	var raw []byte
	var comparisons map[string]api.RollbackStageComparison
	err := s.pool.QueryRow(ctx, `SELECT r.receipt, r.progressive_route_comparisons
		FROM deployment_rollback_operations r JOIN apps a ON a.id=r.app_id
		WHERE r.id=$1 AND r.app_id=$2 AND a.account_id=$3 AND a.status<>'deleted'`,
		mustPgUUID(id), mustPgUUID(app), mustPgUUID(acct)).Scan(&raw, &comparisons)
	r, err := decodeCheckedRollback(raw, err)
	if err != nil {
		return r, err
	}
	if err := refreshRollbackRouting(ctx, s.pool, &r); err != nil {
		return r, err
	}
	attachRollbackStageComparisons(&r, comparisons)
	return r, nil
}
func (s *PgStore) CheckedRollbackForTarget(ctx context.Context, id string) (api.RollbackOperation, error) {
	return decodeCheckedRollback(sqlc.New().CheckedRollbackForTarget(ctx, s.pool, mustPgUUID(id)))
}
func (s *PgStore) ListPendingCheckedRollbacks(ctx context.Context) ([]api.RollbackOperation, error) {
	rows, err := sqlc.New().ListPendingCheckedRollbacks(ctx, s.pool, api.ServiceBindingCheckBatchSize)
	if err != nil {
		return nil, err
	}
	out := []api.RollbackOperation{}
	for _, raw := range rows {
		r, err := decodeCheckedRollback(raw, nil)
		if err != nil {
			return nil, err
		}
		if err := refreshRollbackRouting(ctx, s.pool, &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}
func (s *PgStore) ListPendingCheckedRollbackPage(ctx context.Context, after PendingCheckedRollbackCursor, through time.Time, queue PendingCheckedRollbackQueue) ([]PendingCheckedRollback, error) {
	type pendingRow struct {
		Receipt   []byte
		UpdatedAt time.Time
		ID        string
	}
	rows, err := s.pool.Query(ctx, `
		SELECT receipt, updated_at, id::text
		FROM deployment_rollback_operations
		WHERE status NOT IN ('complete', 'failed')
		  AND (NULLIF($2::text, '') IS NULL OR (updated_at, id) > ($1, NULLIF($2::text, '')::uuid))
		  AND updated_at <= $3
		  AND CASE
		    WHEN status = 'blocked' AND receipt->'progressive' = 'true'::jsonb AND receipt->'stages'->-1 IS NOT NULL
		      THEN CASE WHEN receipt->>'code' = ANY($5::text[]) THEN 'deadline_restoration' ELSE 'restoration' END
		    ELSE 'progress'
		  END = $4
		ORDER BY updated_at, id
		LIMIT $6`, after.UpdatedAt, after.ID, through, queue, rollbackDeadlineStopCodes, api.ServiceBindingCheckBatchSize)
	if err != nil {
		return nil, err
	}
	selected, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pendingRow])
	if err != nil {
		return nil, err
	}
	out := make([]PendingCheckedRollback, 0, len(selected))
	for _, row := range selected {
		r, err := decodeCheckedRollback(row.Receipt, nil)
		if err != nil {
			return nil, err
		}
		if err := refreshRollbackRouting(ctx, s.pool, &r); err != nil {
			return nil, err
		}
		out = append(out, PendingCheckedRollback{Operation: r, Cursor: PendingCheckedRollbackCursor{UpdatedAt: row.UpdatedAt, ID: row.ID}})
	}
	return out, nil
}

// ClaimCheckedRollbackRestoration lets cancellation attempt the exact split
// immediately if it is due and no worker has already reserved it.
func (s *PgStore) ClaimCheckedRollbackRestoration(ctx context.Context, id string) (CheckedRollbackRestorationClaim, error) {
	operationID := mustPgUUID(id)
	if !operationID.Valid {
		return CheckedRollbackRestorationClaim{}, ErrInvalidArgument
	}
	claims, err := s.claimCheckedRollbackRestorations(ctx, 1, operationID)
	if err != nil {
		return CheckedRollbackRestorationClaim{}, err
	}
	if len(claims) == 0 {
		return CheckedRollbackRestorationClaim{}, ErrCheckedRollbackChanged
	}
	return claims[0], nil
}

func (s *PgStore) ClaimCheckedRollbackRestorations(ctx context.Context, limit int) ([]CheckedRollbackRestorationClaim, error) {
	return s.claimCheckedRollbackRestorations(ctx, limit, pgtype.UUID{})
}

// Restoration uses rollback_health_after on blocked splits. Production health
// verification claims the same column only on completed rollbacks.
func (s *PgStore) claimCheckedRollbackRestorations(ctx context.Context, limit int, id pgtype.UUID) ([]CheckedRollbackRestorationClaim, error) {
	rows, err := s.pool.Query(ctx, `
		WITH due AS (
			SELECT r.id, CASE WHEN r.rollback_health_after IS NULL AND r.receipt->>'code' = ANY($2::text[])
				THEN 0 ELSE 1 END AS priority, COALESCE(r.rollback_health_after, r.updated_at) AS ready_at
			FROM deployment_rollback_operations r
			WHERE r.status = 'blocked' AND r.receipt->'progressive' = 'true'::jsonb
			  AND r.receipt->'stages'->-1 IS NOT NULL
			  AND ($3::uuid IS NULL OR r.id = $3)
			  AND (r.rollback_health_after IS NULL OR r.rollback_health_after <= statement_timestamp())
			ORDER BY priority, ready_at, r.id
			LIMIT $1 FOR UPDATE OF r SKIP LOCKED
		), claimed AS (
			UPDATE deployment_rollback_operations r
			SET rollback_health_after = clock_timestamp() + interval '45 seconds'
			FROM due WHERE r.id = due.id
			RETURNING r.id, r.receipt, r.rollback_health_after, due.priority, due.ready_at
		)
		SELECT receipt, rollback_health_after FROM claimed
		ORDER BY priority, ready_at, id`, limit, rollbackDeadlineStopCodes, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var claims []CheckedRollbackRestorationClaim
	for rows.Next() {
		var claim CheckedRollbackRestorationClaim
		if err := rows.Scan(&claim.Operation, &claim.LeaseUntil); err != nil {
			return nil, err
		}
		claims = append(claims, claim)
	}
	return claims, rows.Err()
}

// Release the lease after an attempt. A split still awaiting restoration
// becomes eligible after a cooldown, with its retry time as its queue position.
func (s *PgStore) FinishCheckedRollbackRestoration(ctx context.Context, claim CheckedRollbackRestorationClaim) error {
	_, err := s.pool.Exec(ctx, `UPDATE deployment_rollback_operations
		SET rollback_health_after = CASE WHEN status = 'blocked' THEN clock_timestamp() + interval '30 seconds' END
		WHERE id=$1 AND status IN ('blocked', 'failed') AND rollback_health_after=$2`, claim.Operation.ID, claim.LeaseUntil)
	return err
}

// StopExpiredCheckedRollbackStages records due stops independently of probe
// capacity. It locks only the receipts and skips those another worker holds.
func (s *PgStore) StopExpiredCheckedRollbackStages(ctx context.Context) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	now := time.Now().UTC()
	rows, err := tx.Query(ctx, `
		SELECT r.receipt
		FROM deployment_rollback_operations r
		CROSS JOIN LATERAL (SELECT LEAST(
			CASE WHEN COALESCE(r.receipt->>'audit_id', '') = ''
			     THEN (r.receipt->>'cutover_deadline')::timestamptz END,
			COALESCE((r.receipt->'stages'->-1->'traffic'->>'deadline')::timestamptz, '-infinity')
		) AS due_at) deadline
		WHERE r.status = 'ready'
		  AND r.receipt->'progressive' = 'true'::jsonb
		  AND r.receipt->'stages'->-1 IS NOT NULL
		  AND deadline.due_at <= $1
		ORDER BY deadline.due_at, r.id
		LIMIT $2 FOR UPDATE OF r SKIP LOCKED`, now, api.ServiceBindingCheckBatchSize)
	if err != nil {
		return err
	}
	receipts, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return err
	}
	for _, raw := range receipts {
		r, err := decodeCheckedRollback(raw, nil)
		if err != nil {
			return err
		}
		stage := r.ActiveRollbackStage()
		if stage == nil {
			continue
		}
		code := api.CodeRollbackCutoverExpired
		if r.CutoverExpired(now) {
			r.StoppedAt = &now
		} else {
			if err := refreshRollbackRouting(ctx, tx, &r); err != nil {
				return err
			}
			code = stage.TimeoutCode()
		}
		if err := saveCheckedRollback(ctx, tx, blockedRollback(r, "blocked", code, nil)); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func saveCheckedRollback(ctx context.Context, tx pgx.Tx, r api.RollbackOperation) error {
	if startRollbackHealth(&r) {
		if _, err := tx.Exec(ctx, `UPDATE deployment_rollback_operations
			SET rollback_health_after=clock_timestamp() WHERE id=$1`, r.ID); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return sqlc.New().SaveCheckedRollback(ctx, tx, sqlc.SaveCheckedRollbackParams{ID: mustPgUUID(r.ID), Status: r.Status, Receipt: raw})
}
func rollbackFacts(ctx context.Context, tx pgx.Tx, app, id string) (Deployment, error) {
	raw, err := sqlc.New().CheckedRollbackTargetFacts(ctx, tx, sqlc.CheckedRollbackTargetFactsParams{DeploymentID: mustPgUUID(id), AppID: mustPgUUID(app)})
	if err != nil {
		return Deployment{}, mapErr(err)
	}

	var facts struct {
		ID                 string                `json:"id"`
		AppID              string                `json:"app_id"`
		Scope              string                `json:"scope"`
		Status             DeploymentStatus      `json:"status"`
		TrafficPercent     int                   `json:"traffic_percent"`
		CanaryTotalSteps   int                   `json:"canary_total_steps"`
		CanaryStep         int                   `json:"canary_step"`
		RolloutCompletedAt *time.Time            `json:"rollout_completed_at"`
		RolloutState       string                `json:"rollout_state"`
		RootfsKey          string                `json:"rootfs_key"`
		ImageDigest        string                `json:"image_digest"`
		Runtime            json.RawMessage       `json:"environment_workload_runtime"`
		StageState         json.RawMessage       `json:"stage_state"`
		Handoff            ServiceRolloutHandoff `json:"service_rollout_handoff"`
	}
	err = json.Unmarshal(raw, &facts)
	d := Deployment{ID: facts.ID, AppID: facts.AppID, Scope: facts.Scope, Status: facts.Status, TrafficPercent: facts.TrafficPercent, CanaryTotalSteps: facts.CanaryTotalSteps, CanaryStep: facts.CanaryStep, RolloutState: facts.RolloutState, RolloutCompletedAt: facts.RolloutCompletedAt, RootfsKey: facts.RootfsKey, ImageDigest: facts.ImageDigest, ServiceRolloutHandoff: facts.Handoff, StageState: facts.StageState}
	if len(facts.Runtime) > 0 && string(facts.Runtime) != "null" && string(facts.Runtime) != "{}" {
		d.EnvironmentWorkloadRuntime = string(facts.Runtime)
	}

	return d, err
}
func rollbackCurrentMatches(ctx context.Context, tx pgx.Tx, r api.RollbackOperation) error {
	matches, err := sqlc.New().CheckedRollbackCurrentMatches(ctx, tx, sqlc.CheckedRollbackCurrentMatchesParams{CurrentID: mustPgUUID(r.CurrentDeploymentID), AppID: mustPgUUID(r.AppID), Scopes: servingLaneScopes(r.Scope), TargetID: mustPgUUID(r.TargetDeploymentID)})
	if err != nil {
		return err
	}
	if !matches.Bool {
		return ErrCheckedRollbackChanged
	}
	return nil
}
func (s *PgStore) lockRollbackApp(ctx context.Context, tx pgx.Tx, app string) error {
	a, err := appByIDDB(ctx, tx, app)
	if err != nil {
		return err
	}
	_, err = sqlc.New().LockCheckedRollbackApp(ctx, tx, sqlc.LockCheckedRollbackAppParams{AppID: mustPgUUID(app), AccountID: mustPgUUID(a.AccountID)})
	return mapErr(err)
}
func (s *PgStore) CreateCheckedRollback(ctx context.Context, acct, app, target, current, reason string) (api.RollbackOperation, error) {
	if err := validateCheckedRollbackArguments(acct, app, target, current, reason); err != nil {
		return api.RollbackOperation{}, err
	}
	return retryTrafficSerialization(ctx, func() (api.RollbackOperation, error) {
		return s.createCheckedRollbackOnce(ctx, acct, app, target, current, reason)
	})
}

// Preparing the target re-publishes its revision URL; the binding guard
// (ADR-570) validates that before commit.
func (s *PgStore) createCheckedRollbackOnce(ctx context.Context, acct, app, target, current, reason string) (api.RollbackOperation, error) {
	tx, err := s.beginAppTrafficMutation(ctx, app)
	if err != nil {
		return api.RollbackOperation{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	id, err := checkedRollbackAttemptID(ctx)
	if err != nil {
		return api.RollbackOperation{}, err
	}
	if project, ok := projectRollbackAdmissionFrom(ctx); ok {
		id = project.step.AttemptID
	} else if id != "" {
		q := sqlc.New()
		if _, err = q.LockCheckedRollbackApp(ctx, tx, sqlc.LockCheckedRollbackAppParams{AppID: mustPgUUID(app), AccountID: mustPgUUID(acct)}); err != nil {
			return api.RollbackOperation{}, mapErr(err)
		}
		prior, readErr := decodeCheckedRollback(q.ReadCheckedRollback(ctx, tx, sqlc.ReadCheckedRollbackParams{ID: mustPgUUID(id), AppID: mustPgUUID(app), AccountID: mustPgUUID(acct)}))
		if readErr == nil {
			return api.RollbackOperation{}, checkedRollbackAttemptError(ctx, prior, app, target, current, reason)
		}
		if !errors.Is(readErr, ErrNotFound) {
			return api.RollbackOperation{}, readErr
		}
		a, appErr := appByIDDB(ctx, tx, app)
		d, targetErr := rollbackFacts(ctx, tx, app, target)
		if appErr != nil {
			return api.RollbackOperation{}, appErr
		}
		if targetErr != nil {
			return api.RollbackOperation{}, targetErr
		}
		if !checkedRollbackAttemptMode(a.Manifest.ExecutionMode) || normalizedDeploymentScope(d.Scope) != api.DefaultEnvScope {
			return api.RollbackOperation{}, ErrInvalidArgument
		}
	}
	var r api.RollbackOperation
	if watch, ok := ctx.Value(releaseEventWatchRollbackKey{}).(releaseEventWatchRollback); ok {
		r, err = s.createReleaseEventWatchRollbackTx(ctx, tx, acct, app, target, current, reason, watch)
	} else if claim, ok := routeMonitorRollbackClaim(ctx); ok {
		r, err = s.createMonitorRollbackTx(ctx, tx, acct, app, target, current, reason, claim)
	} else {
		r, err = s.createCheckedRollbackTx(ctx, tx, acct, app, target, current, reason, id)
	}
	if err != nil {
		return r, err
	}
	return r, tx.Commit(ctx)
}
func (s *PgStore) createCheckedRollbackTx(ctx context.Context, tx pgx.Tx, acct, app, target, current, reason, id string) (api.RollbackOperation, error) {
	q := sqlc.New()
	if _, err := q.LockCheckedRollbackApp(ctx, tx, sqlc.LockCheckedRollbackAppParams{AppID: mustPgUUID(app), AccountID: mustPgUUID(acct)}); err != nil {
		return api.RollbackOperation{}, mapErr(err)
	}
	if err := checkLastHealthy(ctx, tx, acct, app, target, current); err != nil {
		return api.RollbackOperation{}, err
	}
	d, err := rollbackFacts(ctx, tx, app, target)
	if err != nil {
		return api.RollbackOperation{}, err
	}
	if d.EnvironmentWorkloadHeld() || d.Status != DeploySuperseded && (d.Status != DeployLive || d.TrafficPercent != 0) {
		return api.RollbackOperation{}, ErrNoRollbackTarget
	}
	// A target whose layers were reclaimed cannot cold boot (Hunt 21 H21-1).
	if err := requireDeploymentLayerArtifactsTx(ctx, tx, target); err != nil {
		return api.RollbackOperation{}, err
	}
	facts, err := q.ServiceRolloutRecipientReadinessConfig(ctx, tx, mustPgUUID(target))
	if err != nil {
		return api.RollbackOperation{}, mapErr(err)
	}
	r := newCheckedRollback(app, d.Scope, target, current, reason, facts.ExecutionMode == api.ExecutionModeService)
	if err := bindRollbackCutover(ctx, &r); err != nil {
		return r, err
	}
	if err := bindRollbackHealth(ctx, &r); err != nil {
		return r, err
	}
	if r.Progressive && facts.ExecutionMode != "" && facts.ExecutionMode != api.ExecutionModeRequest {
		return r, ErrInvalidArgument
	}
	if r.LiveTraffic != nil {
		if err := checkRollbackMonitorTx(ctx, tx, &r, nil); err != nil {
			return r, err
		}
	}
	if id != "" {
		r.ID = id
	}
	if _, err := sqlc.New().LockCheckedRollbackScope(ctx, tx, sqlc.LockCheckedRollbackScopeParams{AppID: mustPgUUID(r.AppID), Scopes: servingLaneScopes(r.Scope)}); err != nil {
		return r, err
	}
	if err := rollbackCurrentMatches(ctx, tx, r); err != nil {
		return r, err
	}
	if err := checkProgressiveRollbackScope(ctx, tx, r, d.Scope); err != nil {
		return r, err
	}
	if source := rollbackVerificationFrom(ctx); source.attempt != "" {
		if err := bindRollbackVerification(ctx, tx, &r, source); err != nil {
			return r, err
		}
	}
	if project, ok := projectRollbackAdmissionFrom(ctx); ok {
		parent, err := lockProjectRollbackClaim(ctx, tx, project.operation)
		if err != nil {
			return r, err
		}
		a, err := appByIDDB(ctx, tx, app)
		if err != nil {
			return r, err
		}
		serving, err := rollbackFacts(ctx, tx, app, current)
		if err != nil {
			return r, err
		}
		if err := project.validate(parent, a, d, serving); err != nil {
			return r, err
		}
		if parent.Phase == api.ProjectRollbackPreparing {
			r.ProjectRollbackID = parent.ID
		}
	}
	if err := checkAppRollbackGraphTx(ctx, tx, app, r.Scope, target); err != nil {
		return r, err
	}
	reusable, err := q.CheckedRollbackReuseLive(ctx, tx, mustPgUUID(target))
	if err != nil {
		return r, err
	}
	reuseLive := reusable.Valid && reusable.Bool
	if reuseLive {
		managed, err := environmentGitOpsManagedForScopeTx(ctx, tx, d.AppID, d.Scope)
		if err != nil {
			return r, err
		}
		if d.EnvironmentWorkloadManaged() || managed {
			return r, ErrInvalidArgument
		}
	}
	if err = preserveRollbackSuccessTx(ctx, tx, d); err != nil {
		return r, err
	}
	if reuseLive {
		r.Status = "ready"
	}

	if err = checkAppRollbackUndoTx(ctx, tx, &r, true); err != nil {
		return r, err
	}
	raw, _ := marshalCheckedRollback(ctx, r)
	err = q.InsertCheckedRollback(ctx, tx, sqlc.InsertCheckedRollbackParams{ID: mustPgUUID(r.ID), AppID: mustPgUUID(app), Scope: r.Scope, TargetID: mustPgUUID(target), CurrentID: mustPgUUID(current), Status: r.Status, Receipt: raw})
	if err != nil {
		return r, mapErr(err)
	}
	project, isProject := projectRollbackAdmissionFrom(ctx)
	if r.LiveTraffic != nil || isProject && (facts.ExecutionMode == "" || facts.ExecutionMode == api.ExecutionModeRequest || r.Service) {
		var parent any
		if isProject {
			parent = project.operation
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_rollback_http_recovery (rollback_id, operation_id, app_id, target_id, service)
			VALUES ($1, $2, $3, $4, $5)`, r.ID, parent, app, target, r.Service); err != nil {
			return r, err
		}
	}
	handoff, _ := json.Marshal(rollbackHandoff(r))
	rolloutState := "pending"
	if r.Service {
		rolloutState = "rolling_out"
	}
	if err = q.PrepareCheckedRollbackTarget(ctx, tx, sqlc.PrepareCheckedRollbackTargetParams{TargetID: mustPgUUID(target), RolloutState: rolloutState, Handoff: handoff, ReuseLive: reuseLive}); err != nil {
		return r, err
	}
	fields := map[string]string{"app_id": app, "deployment_id": target}
	if reuseLive {
		if r.Service {
			fields["kind"], fields["status"] = "service_rollout", "live"
			payload, _ := json.Marshal(fields)
			if err = q.NotifyRetainedCheckedRollback(ctx, tx, string(payload)); err != nil {
				return r, err
			}
		}
	} else {
		payload, _ := json.Marshal(fields)
		if err = db.EnqueueDurableNotificationTx(ctx, tx, db.NotifySnapshotPrime, string(payload)); err != nil {
			return r, err
		}
	}

	return r, nil
}
func (s *PgStore) markCheckedRollbackReadyTx(ctx context.Context, tx pgx.Tx, d Deployment, r api.RollbackOperation) error {
	locked, err := decodeCheckedRollback(sqlc.New().LockCheckedRollback(ctx, tx, sqlc.LockCheckedRollbackParams{ID: mustPgUUID(r.ID), AppID: mustPgUUID(r.AppID)}))
	if err != nil {
		return err
	}
	r = locked
	if r.Status != "preparing" || d.Status != DeploySnapshotting || d.TrafficPercent != 0 {
		return ErrCheckedRollbackChanged
	}
	if _, err = sqlc.New().LockCheckedRollbackScope(ctx, tx, sqlc.LockCheckedRollbackScopeParams{AppID: mustPgUUID(r.AppID), Scopes: servingLaneScopes(r.Scope)}); err != nil {
		return err
	}
	if err = rollbackCurrentMatches(ctx, tx, r); err != nil {
		return err
	}
	if err = sqlc.New().MarkCheckedRollbackReady(ctx, tx, mustPgUUID(d.ID)); err != nil {
		return err
	}
	snap, policy, err := s.captureDeploymentOpenAPISnapshotTx(ctx, tx, d)
	if err != nil {
		return err
	}
	if err = persistDeploymentSnapshotsDBTX(ctx, tx, snap, policy, true); err != nil {
		return err
	}
	r.Status = "ready"
	r.UpdatedAt = time.Now().UTC()
	return saveCheckedRollback(ctx, tx, r)
}
func (s *PgStore) CommitCheckedRollback(ctx context.Context, snapshot api.RollbackOperation) (api.RollbackOperation, error) {
	if snapshot.ActiveRollbackStage() != nil {
		return snapshot, ErrCheckedRollbackChanged
	}
	return s.commitCheckedRollback(ctx, snapshot, nil)
}

func (s *PgStore) commitCheckedRollback(ctx context.Context, snapshot api.RollbackOperation, probes []api.DatabaseSwitchProbe) (api.RollbackOperation, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return snapshot, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err = pgLockProductionLifecycleApp(ctx, tx, snapshot.AppID); err != nil {
		return snapshot, err
	}
	if err = s.lockRollbackApp(ctx, tx, snapshot.AppID); err != nil {
		return snapshot, err
	}
	q := sqlc.New()
	raw, readErr := q.LockCheckedRollback(ctx, tx, sqlc.LockCheckedRollbackParams{ID: mustPgUUID(snapshot.ID), AppID: mustPgUUID(snapshot.AppID)})
	r, err := decodeCheckedRollback(raw, readErr)
	if err != nil {
		return r, err
	}
	if r.TargetDeploymentID != snapshot.TargetDeploymentID || r.CurrentDeploymentID != snapshot.CurrentDeploymentID || r.Status != "ready" && r.Status != "blocked" {
		return r, ErrCheckedRollbackChanged
	}
	if r.CutoverExpired(time.Now()) {
		return r, ErrRollbackCutoverExpired
	}
	stage := r.ActiveRollbackStage()
	if r.Progressive != snapshot.Progressive || r.GuardRegressions != snapshot.GuardRegressions || r.TrafficWindowSeconds != snapshot.TrafficWindowSeconds ||
		r.UndoOnLatencyFailure != snapshot.UndoOnLatencyFailure ||
		r.Progressive && (!r.UpdatedAt.Equal(snapshot.UpdatedAt) || r.PreCutoverHealth == nil ||
			r.Verification == nil || r.LiveTraffic == nil || !r.LiveTraffic.VerifyLatency || r.Service || r.ProjectRollbackID != "" ||
			r.UndoOf != "" || stage != nil && r.Status == "blocked") {
		return r, ErrCheckedRollbackChanged
	}
	if r.LiveTraffic != nil && stage == nil {
		if err := checkRollbackMonitorTx(ctx, tx, &r, nil); err != nil {
			return r, err
		}
	}
	d, err := rollbackFacts(ctx, tx, r.AppID, r.TargetDeploymentID)
	if err != nil {
		return r, err
	}
	if d.Status != DeployLive || stage == nil && d.TrafficPercent != 0 {
		return r, ErrCheckedRollbackChanged
	}
	if err = checkAppRollbackGraphTx(ctx, tx, r.AppID, r.Scope, d.ID); err != nil {
		return r, err
	}
	if _, err = q.LockCheckedRollbackScope(ctx, tx, sqlc.LockCheckedRollbackScopeParams{AppID: mustPgUUID(r.AppID), Scopes: servingLaneScopes(r.Scope)}); err != nil {
		return r, err
	}
	if stage != nil {
		err = matchRollbackSplit(ctx, tx, r)
	} else {
		err = rollbackCurrentMatches(ctx, tx, r)
	}
	if err != nil {
		return r, err
	}
	if r.Progressive {
		if err = checkProgressiveRollbackScope(ctx, tx, r, d.Scope); err != nil {
			return r, err
		}
		if err = checkProgressiveRollbackGateways(ctx, tx); err != nil {
			return r, err
		}
	}
	if r.PreCutoverHealth != nil {
		app, appErr := appByIDDB(ctx, tx, r.AppID)
		if appErr != nil {
			return r, appErr
		}
		if err = authorizePreCutover(r, snapshot, app, time.Now().UTC()); err != nil {
			return r, err
		}
		var changed bool
		err = tx.QueryRow(ctx, `select exists(select 1 from deployments where app_id=$1 and id in ($2,$3)
			and greatest(promoted_at,rollout_completed_at)>$4)`, r.AppID, r.CurrentDeploymentID, r.TargetDeploymentID, *r.PreCutoverHealth.StartedAt).Scan(&changed)
		if err != nil {
			return r, err
		}
		if changed {
			return r, ErrCheckedRollbackChanged
		}
		if stage != nil {
			passed, failure, err := checkRollbackStage(ctx, tx, &r, app.AccountID, probes)
			if err != nil {
				return r, err
			}
			if failure != "" {
				return s.commitFailedRollbackStage(ctx, tx, r, app.AccountID, failure)
			}
			if !passed {
				r.UpdatedAt = time.Now().UTC()
				if err = saveCheckedRollback(ctx, tx, r); err != nil {
					return r, err
				}
				return r, tx.Commit(ctx)
			}
		}
	}
	facts, err := q.ServiceRolloutRecipientReadinessConfig(ctx, tx, mustPgUUID(d.ID))
	if err != nil {
		return r, mapErr(err)
	}
	if r.Service != (facts.ExecutionMode == api.ExecutionModeService) || r.Progressive && facts.ExecutionMode != "" && facts.ExecutionMode != api.ExecutionModeRequest {
		return r, ErrCheckedRollbackChanged
	}
	if facts.ExecutionMode == api.ExecutionModeWorker {
		if err := checkRollbackWorkerTx(ctx, tx, d, r); err != nil {
			return r, err
		}
	}
	review, err := readCheckedRollbackReleaseReview(raw)
	if err != nil {
		return r, err
	}
	runs, err := releaseRunsCrossedByDBTX(ctx, tx, r.AppID, d.ID)
	if err != nil {
		return r, err
	}
	undone, err := q.ListReleasesUndoneByDatabaseSwitches(ctx, tx, sqlc.ListReleasesUndoneByDatabaseSwitchesParams{AppID: mustPgUUID(r.AppID), Scope: r.Scope})
	if err != nil {
		return r, err
	}
	if err = checkRollbackReleaseReview(d.ID, runs, undone, review); err != nil {
		return r, err
	}
	ctx = WithCheckedRollbackReleaseReview(ctx, review)
	if r.Trigger == api.ReleaseEventLossRollbackTrigger || r.Trigger == api.ReleaseEventExecutionRollbackTrigger {
		if _, err := checkReleaseEventLossRollbackTarget(ctx, tx, r.AppID, r.ID, r.TargetDeploymentID, r.CurrentDeploymentID); err != nil {
			return r, err
		}
	}
	if r.Trigger == api.ReleaseEventExecutionRollbackTrigger {
		row, err := lockReleaseEventExecutionRollback(ctx, tx, r.AppID, r.ID, r.TargetDeploymentID, r.CurrentDeploymentID)
		if err != nil {
			return r, err
		}
		if err := checkReleaseEventExecutionRollbackEvidence(ctx, tx, mustPgUUID(r.ID), row, s.releaseEventExecutionAnswerGrace()); err != nil {
			return r, err
		}
	}
	ctx = withCheckedRollback(ctx, r.ID)
	if _, err = q.AuthorizeCheckedRollback(ctx, tx, r.ID); err != nil {
		return r, err
	}
	if err = s.authorizeProductionLifecycle(ctx, tx, d.ID, false); err != nil {
		return r, err
	}
	if err = pgAuthorizeBindingRelease(ctx, tx); err != nil {
		return r, err
	}
	if r.ProjectRollbackID != "" {
		if err = checkMCPTaskCompatibilityCutoverTx(ctx, tx, r.AppID, r.Scope, d.ID); err != nil {
			return r, err
		}
		if r.Service {
			ready, desired, err := pgServiceRolloutReadyReplicas(ctx, tx, r.AppID, d.ID)
			if err != nil {
				return r, err
			}
			if len(ready) < ServiceRolloutReadyTarget(desired, 100) {
				return r, ErrServiceRolloutNotReady
			}
		}
		if err = authorizeProjectRollbackCutover(ctx, tx, r); err != nil {
			return r, err
		}
	}
	if err = checkAppRollbackUndoTx(ctx, tx, &r, false); err != nil {
		return r, err
	}
	if r.Progressive && len(r.Stages) < 2 {
		if err = checkMCPTaskCompatibilityCutoverTx(ctx, tx, r.AppID, r.Scope, d.ID); err != nil {
			return r, err
		}
		percent := 10
		if stage != nil {
			percent = 50
		}
		err = startRollbackStage(ctx, tx, &r, percent)
		return r, err
	}
	if !r.Progressive {
		if err = holdAppRollbackUndoTx(ctx, tx, &r); err != nil {
			return r, err
		}
	}
	if r.Service {
		d, err = s.beginServiceRolloutCutoverTx(WithServiceRolloutBindingRequest(ctx, r.ID), tx, d.ID)
		if err != nil {
			return r, err
		}
		r.Status = "routing"
		r.AuditID = d.ServiceRolloutHandoff.BindingsCheck.AuditID
	} else {
		if err = checkMCPTaskCompatibilityCutoverTx(ctx, tx, r.AppID, r.Scope, d.ID); err != nil {
			return r, err
		}
		if err = consumeMCPTaskMigrationOverrideTx(ctx, tx, d.ID); err != nil {
			return r, err
		}
		if err = q.RetainCheckedRollbackPredecessor(ctx, tx, mustPgUUID(r.CurrentDeploymentID)); err != nil {
			return r, err
		}
		if err = q.CutoverCheckedRollbackTarget(ctx, tx, mustPgUUID(d.ID)); err != nil {
			return r, mapErr(err)
		}
		if err = q.RetireCheckedRollbackSiblings(ctx, tx, sqlc.RetireCheckedRollbackSiblingsParams{AppID: mustPgUUID(r.AppID), Scopes: servingLaneScopes(r.Scope), TargetID: mustPgUUID(d.ID)}); err != nil {
			return r, err
		}
		if r.Progressive {
			// The predecessor becomes eligible for an undo hold when the
			// final cutover ends its partial serving period.
			if err = holdAppRollbackUndoTx(ctx, tx, &r); err != nil {
				return r, err
			}
		}
		data, _ := json.Marshal(map[string]any{"request_id": r.ID, "target_deployment_id": r.TargetDeploymentID, "current_deployment_id": r.CurrentDeploymentID, "phase": "complete", "reason": r.Reason, "binding_fences": bindingReleaseFences(ctx), "crossed_releases": checkedRollbackCrossedReleaseIDs(ctx)})
		audit, err := q.AppendServiceRolloutBindingAudit(ctx, tx, sqlc.AppendServiceRolloutBindingAuditParams{DeploymentID: mustPgUUID(d.ID), AppID: mustPgUUID(r.AppID), Kind: string(DeployRolledBack), Actor: "apid:checked_rollback", Data: data})
		if err != nil {
			return r, err
		}
		r.Status = "complete"
		now := time.Now().UTC()
		r.CompletedAt = &now
		if r.Progressive && !r.PassedRollbackStages() {
			return r, ErrCheckedRollbackChanged
		}
		r.AuditID = strconv.FormatInt(audit, 10)
		if r.VerificationPath != "" {
			r.ServingVerification = &api.PromotionServingVerification{Status: api.PromotionServingPending,
				ExpectedDeploymentID: r.TargetDeploymentID, CheckedAt: now}
			if err := scheduleRollbackCheck(ctx, tx, r.ID); err != nil {
				return r, err
			}
		}
	}
	r.Code = ""
	r.Blockers = nil
	r.UpdatedAt = time.Now().UTC()
	if err = saveCheckedRollback(ctx, tx, r); err != nil {
		return r, err
	}
	if err = startProjectRollbackHTTPRecovery(ctx, tx, r.ID); err != nil {
		return r, err
	}
	if err = notifyRollbackWeights(ctx, tx, r); err != nil {
		return r, err
	}

	if err = commitRollbackPublication(ctx, tx, r, stage); err != nil {
		return snapshot, fmt.Errorf("commit checked rollback: %w", err)
	}
	return r, nil
}
func (s *PgStore) UpdateCheckedRollback(ctx context.Context, snapshot api.RollbackOperation, status, code string, blockers []api.BindingCheckFinding) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	cancel, cancelling := ctx.Value(cancelRollbackKey{}).(rollbackCancellation)
	latchOnly := !cancelling && ctx.Value(deferStageRestoreKey{}) == true
	// A worker recording a failed split changes only the receipt. It can
	// fence progress while the app or serving lane is busy.
	if snapshot.Progressive && !latchOnly {
		if err = pgLockProductionLifecycleApp(ctx, tx, snapshot.AppID); err != nil {
			return err
		}
	}
	q := sqlc.New()
	if cancelling {
		if _, err = q.LockCheckedRollbackApp(ctx, tx, sqlc.LockCheckedRollbackAppParams{AppID: mustPgUUID(snapshot.AppID), AccountID: mustPgUUID(cancel.account)}); err != nil {
			return mapErr(err)
		}
	} else if !latchOnly {
		if err = s.lockRollbackApp(ctx, tx, snapshot.AppID); err != nil {
			return err
		}
	}
	r, err := decodeCheckedRollback(q.LockCheckedRollback(ctx, tx, sqlc.LockCheckedRollbackParams{ID: mustPgUUID(snapshot.ID), AppID: mustPgUUID(snapshot.AppID)}))
	if err != nil {
		return err
	}
	if lease, claimed := ctx.Value(checkedRollbackRestorationLeaseKey{}).(checkedRollbackRestorationLease); claimed {
		if lease.id != r.ID || r.Status != "blocked" || r.ActiveRollbackStage() == nil {
			return ErrCheckedRollbackChanged
		}
		var owned bool
		if err := tx.QueryRow(ctx, `SELECT COALESCE(rollback_health_after=$2 AND rollback_health_after>clock_timestamp(), false)
			FROM deployment_rollback_operations WHERE id=$1`, r.ID, lease.until).Scan(&owned); err != nil {
			return err
		}
		if !owned {
			return ErrCheckedRollbackChanged
		}
	}
	if latchOnly {
		if r.Status != snapshot.Status || !sameActiveRollbackStage(r, snapshot) {
			return ErrCheckedRollbackChanged
		}
		// A healthy round can refresh the receipt while another worker
		// observes a failure on the same split. Latch that failure against
		// the current receipt while holding the operation lock.
		if r.Status == "ready" && code == CodeRollbackStageHealthFailed {
			snapshot.UpdatedAt = r.UpdatedAt
		}
	}
	status, code, blockers, err = checkedRollbackTransition(ctx, &r, snapshot, status, code, blockers)
	if err != nil {
		return err
	}
	if r.ActiveRollbackStage() != nil {
		if cancel.deferRestore || latchOnly {
			if !cancelling && !r.UpdatedAt.Equal(snapshot.UpdatedAt) {
				return ErrCheckedRollbackChanged
			}
			r = blockedRollback(r, "blocked", code, blockers)
			if err = saveCheckedRollback(ctx, tx, r); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
		if status != "failed" && status != "blocked" {
			return ErrCheckedRollbackChanged
		}
		if _, err = q.LockCheckedRollbackScope(ctx, tx, sqlc.LockCheckedRollbackScopeParams{AppID: mustPgUUID(r.AppID), Scopes: servingLaneScopes(r.Scope)}); err != nil {
			return err
		}
		return s.failRollbackStage(ctx, tx, &r, code, blockers)
	}
	d, err := rollbackFacts(ctx, tx, r.AppID, r.TargetDeploymentID)
	if err != nil {
		return err
	}
	if r.StoppedAt != nil && d.TrafficPercent != 0 {
		return ErrCheckedRollbackChanged
	}
	done := CheckedRollbackCompleted(r, d)
	if status == "complete" && !done {
		return ErrCheckedRollbackChanged
	}
	if status == "failed" && done {
		status, code, blockers = "complete", "", nil
	}
	r = blockedRollback(r, status, code, blockers)
	if status == "complete" && d.ServiceRolloutHandoff.CompletedAt != nil {
		r.CompletedAt = d.ServiceRolloutHandoff.CompletedAt
	}
	if err = saveCheckedRollback(ctx, tx, r); err != nil {
		return err
	}
	if status == "failed" && d.TrafficPercent == 0 {
		releasePreparation := r.StoppedAt != nil || r.ProjectRollbackID != "" || code == api.CodeProjectRollbackPaused
		if releasePreparation {
			if _, err = tx.Exec(ctx, `UPDATE deployments SET service_rollout_handoff = '{}'::jsonb WHERE id = $1`, d.ID); err != nil {
				return err
			}
		}
		if err = q.FailCheckedRollbackTarget(ctx, tx, mustPgUUID(d.ID)); err != nil {
			return err
		}
		if releasePreparation {
			if _, err = tx.Exec(ctx, `SELECT pg_notify($2,
				jsonb_build_object('app_id', app_id, 'deployment_id', id, 'status', status)::text)
				FROM deployments WHERE id = $1`, d.ID, db.NotifyDeploymentChanged); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}
