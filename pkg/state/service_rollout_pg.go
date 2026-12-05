package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type pgServiceRolloutLiveRow struct {
	id        string
	createdAt time.Time
	service   bool
}

func previousServiceRolloutRow(target Deployment, rows []pgServiceRolloutLiveRow) (pgServiceRolloutLiveRow, bool) {
	var previous pgServiceRolloutLiveRow
	found := false
	for _, row := range rows {
		if pinned := target.ServiceRolloutHandoff.PredecessorDeploymentID; pinned != "" && row.id != pinned {
			continue
		}
		if row.id == target.ID || row.service {
			continue
		}
		if target.ServiceRolloutHandoff.PredecessorDeploymentID == "" && !row.createdAt.Before(target.CreatedAt) && !target.CreatedAt.IsZero() {
			continue
		}
		if !found || row.createdAt.After(previous.createdAt) ||
			(row.createdAt.Equal(previous.createdAt) && row.id > previous.id) {
			previous = row
			found = true
		}
	}
	return previous, found
}

func validServiceRolloutHandoff(h ServiceRolloutHandoff) bool {
	if h.Action != ServiceRolloutActionPromote && h.Action != ServiceRolloutActionAbort {
		return false
	}
	switch h.Phase {
	case ServiceRolloutPhasePending, ServiceRolloutPhaseRouting, ServiceRolloutPhaseDraining, ServiceRolloutPhaseComplete:
		return h.RetryCount >= 0
	default:
		return false
	}
}

// loadAndLockServiceRollout locks in the same order as CreateDeployment:
// parent app first, then the live rows for the target scope. This makes the
// finalizer/aborter serialize with a deploy that is trying to change the same
// generation set.
func (s *PgStore) loadAndLockServiceRollout(ctx context.Context, tx pgx.Tx, id string) (Deployment, []pgServiceRolloutLiveRow, error) {
	if _, err := pgLockCanaryRouteSnapshot(ctx, tx, id); err != nil {
		return Deployment{}, nil, err
	}
	var appID string
	if err := tx.QueryRow(ctx, `select app_id from deployments where id = $1`, id).Scan(&appID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Deployment{}, nil, ErrNotFound
		}
		return Deployment{}, nil, fmt.Errorf("state: service rollout app lookup: %w", err)
	}
	var locked int
	if err := tx.QueryRow(ctx, `select 1 from apps where id = $1 for update`, appID).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Deployment{}, nil, ErrNotFound
		}
		return Deployment{}, nil, fmt.Errorf("state: service rollout app lock: %w", err)
	}
	target, err := scanDeploymentWithRootfs(tx.QueryRow(ctx,
		`select `+deploymentSelectColumnsWithRootfs+` from deployments where id = $1 for update`, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrNotFound) {
			return Deployment{}, nil, ErrNotFound
		}
		return Deployment{}, nil, fmt.Errorf("state: service rollout target load: %w", err)
	}
	if target.Status != DeployLive || !IsServiceRollout(target) {
		return Deployment{}, nil, ErrServiceRolloutInvalid
	}
	rows, err := tx.Query(ctx,
		`select id, created_at, canary_total_steps, rollout_state
		   from deployments
		  where app_id = $1 and scope = $2 and status = 'live'
		  order by id
		  for update`, target.AppID, target.Scope)
	if err != nil {
		return Deployment{}, nil, fmt.Errorf("state: service rollout live lock: %w", err)
	}
	defer rows.Close()
	live := make([]pgServiceRolloutLiveRow, 0)
	for rows.Next() {
		var row pgServiceRolloutLiveRow
		var canaryTotal int
		var rolloutState string
		if err := rows.Scan(&row.id, &row.createdAt, &canaryTotal, &rolloutState); err != nil {
			return Deployment{}, nil, fmt.Errorf("state: service rollout live scan: %w", err)
		}
		row.service = canaryTotal == 0 && rolloutState == "rolling_out"
		live = append(live, row)
	}
	if err := rows.Err(); err != nil {
		return Deployment{}, nil, fmt.Errorf("state: service rollout live iterate: %w", err)
	}
	return target, live, nil
}

// FinalizeServiceRollout promotes a ready service generation in one
// transaction. Older live rows are removed from the serving set before the
// target is stamped complete, which also satisfies the overlap index.
func (s *PgStore) FinalizeServiceRollout(ctx context.Context, id string) (Deployment, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Deployment{}, fmt.Errorf("state: finalize service rollout begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	target, rows, err := s.loadAndLockServiceRollout(ctx, tx, id)
	if err != nil {
		return Deployment{}, err
	}
	if target.ServiceRolloutHandoff.ActiveAbort() || len(target.ServiceRolloutHandoff.RetiringInstanceIDs) > 0 {
		return target, ErrServiceRolloutInvalid
	}
	previous, _ := previousServiceRolloutRow(target, rows)
	target, err = s.prepareServiceBinding(ctx, tx, target, ServiceRolloutActionPromote, target.ID, previous.id, target.ServiceRolloutHandoff.Reason)
	if err != nil {
		return target, err
	}
	var manifestJSON []byte
	if err := tx.QueryRow(ctx, `select coalesce(manifest, '{}'::jsonb) from apps where id = $1`, target.AppID).Scan(&manifestJSON); err != nil {
		return Deployment{}, fmt.Errorf("state: finalize service rollout app manifest: %w", err)
	}
	var manifest AppManifest
	if err := json.Unmarshal(manifestJSON, &manifest); err != nil {
		return Deployment{}, fmt.Errorf("state: finalize service rollout decode manifest: %w", err)
	}
	if manifest.RevisionPinTTLSeconds > 0 && manifest.RevisionPinTTLSeconds <= api.RevisionPinMaxTTLSeconds {
		if err := sqlc.New().RetainServingDeploymentSiblings(ctx, tx, sqlc.RetainServingDeploymentSiblingsParams{AppID: mustPgUUID(target.AppID), Scope: target.Scope, TargetID: mustPgUUID(target.ID), Ttl: int32(manifest.RevisionPinTTLSeconds)}); err != nil {
			return Deployment{}, fmt.Errorf("state: finalize service rollout retain siblings: %w", err)
		}
	}
	if err := retireLiveDeploymentSiblingsTx(ctx, tx, target.AppID, target.Scope, target.ID); err != nil {
		return Deployment{}, fmt.Errorf("state: finalize service rollout retire siblings: %w", err)
	}
	now := time.Now().UTC()
	handoff := target.ServiceRolloutHandoff
	handoff.Action = ServiceRolloutActionPromote
	handoff.Phase = ServiceRolloutPhaseComplete
	handoff.LastError = ""
	handoff.CompletedAt = &now
	handoff.UpdatedAt = &now
	handoffJSON, err := json.Marshal(handoff)
	if err != nil {
		return Deployment{}, fmt.Errorf("state: finalize service rollout encode handoff: %w", err)
	}
	updated, err := scanDeploymentWithRootfs(tx.QueryRow(ctx,
		`update deployments set
		    traffic_percent = 100,
		    rollout_state = 'complete',
		    rollout_completed_at = $2,
		    rollout_aborted_at = null,
		    rollout_aborted_reason = '',
		    service_rollout_handoff = $3::jsonb
		  where id = $1
		  returning `+deploymentSelectColumnsWithRootfs, target.ID, now, handoffJSON))
	if err != nil {
		return Deployment{}, fmt.Errorf("state: finalize service rollout update: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Deployment{}, fmt.Errorf("state: finalize service rollout commit: %w", err)
	}
	return updated, nil
}

// BeginServiceRolloutCutover makes the ready candidate the only
// positive-weight live generation while deliberately retaining the previous
// generation as live. Gateways refresh and acknowledge this state before
// FinalizeServiceRollout supersedes the predecessor.
func (s *PgStore) BeginServiceRolloutCutover(ctx context.Context, id string) (Deployment, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Deployment{}, fmt.Errorf("state: begin service rollout cutover: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	updated, err := s.beginServiceRolloutCutoverTx(ctx, tx, id)
	if err != nil {
		return updated, err
	}
	if err := tx.Commit(ctx); err != nil {
		return updated, err
	}
	return updated, nil
}
func (s *PgStore) beginServiceRolloutCutoverTx(ctx context.Context, tx pgx.Tx, id string) (Deployment, error) {
	target, rows, err := s.loadAndLockServiceRollout(ctx, tx, id)
	if err != nil {
		return Deployment{}, err
	}
	if target.ServiceRolloutHandoff.ActiveAbort() {
		return target, ErrServiceRolloutInvalid
	}
	if err := checkMCPTaskCompatibilityCutoverTx(ctx, tx, target.AppID, target.Scope, target.ID); err != nil {
		return target, err
	}
	previous, _ := previousServiceRolloutRow(target, rows)
	percent := serviceRolloutTraffic(ctx)
	if percent < target.TrafficPercent || (percent < 100 && previous.id == "") {
		return target, ErrServiceRolloutInvalid
	}
	target, err = s.prepareServiceBinding(ctx, tx, target, ServiceRolloutActionPromote, target.ID, previous.id, target.ServiceRolloutHandoff.Reason)
	if err != nil {
		return target, err
	}
	if percent < 100 {
		traffic, err := sqlc.New().ServiceRolloutRecipientTraffic(ctx, tx, mustPgUUID(previous.id))
		if err != nil {
			return target, err
		}
		if traffic <= 0 {
			return target, ErrServiceRolloutInvalid
		}
		ready, desired, err := pgServiceRolloutReadyReplicas(ctx, tx, target.AppID, previous.id)
		if err != nil {
			return target, err
		}
		if len(ready) < ServiceRolloutPredecessorTarget(desired, percent) {
			return target, ErrServiceRolloutNotReady
		}
	}
	var manifestJSON []byte
	if err := tx.QueryRow(ctx, `select coalesce(manifest, '{}'::jsonb) from apps where id = $1`, target.AppID).Scan(&manifestJSON); err != nil {
		return Deployment{}, fmt.Errorf("state: begin service rollout app manifest: %w", err)
	}
	var manifest AppManifest
	if err := json.Unmarshal(manifestJSON, &manifest); err != nil {
		return Deployment{}, fmt.Errorf("state: begin service rollout decode manifest: %w", err)
	}
	if manifest.RevisionPinTTLSeconds > 0 && manifest.RevisionPinTTLSeconds <= api.RevisionPinMaxTTLSeconds {
		if err := sqlc.New().RetainServingDeploymentSiblings(ctx, tx, sqlc.RetainServingDeploymentSiblingsParams{AppID: mustPgUUID(target.AppID), Scope: target.Scope, TargetID: mustPgUUID(target.ID), Ttl: int32(manifest.RevisionPinTTLSeconds)}); err != nil {
			return Deployment{}, fmt.Errorf("state: begin service rollout retain predecessor: %w", err)
		}
	}
	if err := sqlc.New().SetServiceRolloutStepTraffic(ctx, tx, sqlc.SetServiceRolloutStepTrafficParams{
		AppID: mustPgUUID(target.AppID), Scope: target.Scope, DeploymentID: mustPgUUID(target.ID),
		PredecessorID: mustPgUUID(previous.id), TrafficPercent: int32(percent),
	}); err != nil {
		return Deployment{}, fmt.Errorf("state: begin service rollout step weights: %w", err)
	}
	now := time.Now().UTC()
	handoff := target.ServiceRolloutHandoff
	if handoff.StartedAt == nil || handoff.Action != ServiceRolloutActionPromote {
		handoff.StartedAt = &now
	}
	handoff.Action = ServiceRolloutActionPromote
	handoff.Phase = ServiceRolloutPhaseRouting
	handoff.PredecessorDeploymentID = previous.id
	handoff.RetryCount++
	handoff.LastError = ""
	handoff.UpdatedAt = &now
	handoff.CompletedAt = nil
	target.ServiceRolloutHandoff = handoff
	target, err = completeServiceBinding(ctx, tx, target)
	if err != nil {
		return target, err
	}
	handoff = target.ServiceRolloutHandoff
	handoffJSON, err := json.Marshal(handoff)
	if err != nil {
		return Deployment{}, fmt.Errorf("state: begin service rollout cutover encode handoff: %w", err)
	}
	updated, err := scanDeploymentWithRootfs(tx.QueryRow(ctx,
		`update deployments set service_rollout_handoff = $2::jsonb
		  where id = $1 returning `+deploymentSelectColumnsWithRootfs, target.ID, handoffJSON))
	if err != nil {
		return Deployment{}, fmt.Errorf("state: begin service rollout cutover reload: %w", err)
	}
	return updated, nil
}

func (s *PgStore) BeginServiceRolloutAbort(ctx context.Context, id string) (Deployment, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Deployment{}, fmt.Errorf("state: begin service rollout abort: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	target, rows, err := s.loadAndLockServiceRollout(ctx, tx, id)
	if err != nil {
		return Deployment{}, err
	}
	if !target.ServiceRolloutHandoff.ActiveAbort() {
		return target, ErrServiceRolloutInvalid
	}
	previous, found := previousServiceRolloutRow(target, rows)
	if !found || (target.ServiceRolloutHandoff.PredecessorDeploymentID != "" && target.ServiceRolloutHandoff.PredecessorDeploymentID != previous.id) {
		return target, ErrServiceRolloutInvalid
	}
	if err := checkUnreviewedRollbackTx(ctx, tx, target.AppID, target.Scope, previous.id); err != nil {
		return target, err
	}
	target, err = s.prepareServiceBinding(ctx, tx, target, ServiceRolloutActionAbort, previous.id, previous.id, target.ServiceRolloutHandoff.Reason)
	if err != nil {
		return target, err
	}
	if err := sqlc.New().RestoreServiceRolloutTraffic(ctx, tx, sqlc.RestoreServiceRolloutTrafficParams{
		AppID: mustPgUUID(target.AppID), Scope: target.Scope, PredecessorID: mustPgUUID(previous.id),
	}); err != nil {
		return Deployment{}, fmt.Errorf("state: begin service rollout abort weights: %w", err)
	}
	now := time.Now().UTC()
	handoff := target.ServiceRolloutHandoff
	handoff.Phase = ServiceRolloutPhaseRouting
	handoff.PredecessorDeploymentID = previous.id
	handoff.RetryCount++
	handoff.LastError = ""
	handoff.UpdatedAt = &now
	handoff.CompletedAt = nil
	target.ServiceRolloutHandoff = handoff
	target, err = completeServiceBinding(ctx, tx, target)
	if err != nil {
		return target, err
	}
	handoff = target.ServiceRolloutHandoff
	handoffJSON, err := json.Marshal(handoff)
	if err != nil {
		return Deployment{}, fmt.Errorf("state: begin service rollout abort encode handoff: %w", err)
	}
	updated, err := scanDeploymentWithRootfs(tx.QueryRow(ctx,
		`update deployments set service_rollout_handoff = $2::jsonb
		  where id = $1 returning `+deploymentSelectColumnsWithRootfs, target.ID, handoffJSON))
	if err != nil {
		return Deployment{}, fmt.Errorf("state: begin service rollout abort reload: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Deployment{}, fmt.Errorf("state: begin service rollout abort commit: %w", err)
	}
	return updated, nil
}

func (s *PgStore) UpdateServiceRolloutHandoff(ctx context.Context, id string, handoff ServiceRolloutHandoff) (Deployment, error) {
	if !validServiceRolloutHandoff(handoff) {
		return Deployment{}, ErrServiceRolloutInvalid
	}
	payload, err := json.Marshal(handoff)
	if err != nil {
		return Deployment{}, fmt.Errorf("state: encode service rollout handoff: %w", err)
	}
	updated, err := scanDeploymentWithRootfs(s.pool.QueryRow(ctx,
		`update deployments
		    set service_rollout_handoff = ($2::jsonb - 'bindings_check' - 'retiring_instance_ids') || jsonb_strip_nulls(jsonb_build_object('bindings_check', service_rollout_handoff->'bindings_check', 'retiring_instance_ids', service_rollout_handoff->'retiring_instance_ids'))
		  where id = $1 and status = 'live' and canary_total_steps = 0 and rollout_state = 'rolling_out'
		    and (coalesce(service_rollout_handoff->>'action', '') <> 'abort'
		         or coalesce(service_rollout_handoff->>'phase', '') = 'complete'
		         or $3 = 'abort')
		    and (coalesce(service_rollout_handoff->>'action', '') <> $3
		         or coalesce((service_rollout_handoff->>'generation')::bigint, 0) <= $4)
		  returning `+deploymentSelectColumnsWithRootfs, id, payload, handoff.Action, handoff.Generation))
	if errors.Is(err, ErrNotFound) {
		return Deployment{}, ErrServiceRolloutInvalid
	}
	if err != nil {
		return Deployment{}, fmt.Errorf("state: update service rollout handoff: %w", err)
	}
	return updated, nil
}

// AbortServiceRollout restores the newest older stable generation and closes
// the failed target atomically. The target remains in deployment history with
// an explicit aborted reason for operator visibility.
func (s *PgStore) AbortServiceRollout(ctx context.Context, id, reason string) (Deployment, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Deployment{}, fmt.Errorf("state: abort service rollout begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	target, rows, err := s.loadAndLockServiceRollout(ctx, tx, id)
	if err != nil {
		return Deployment{}, err
	}
	if len(target.ServiceRolloutHandoff.RetiringInstanceIDs) > 0 {
		return target, ErrServiceRolloutInvalid
	}
	previous, _ := previousServiceRolloutRow(target, rows)
	if err := checkUnreviewedRollbackTx(ctx, tx, target.AppID, target.Scope, previous.id); err != nil {
		return target, err
	}
	target, err = s.prepareServiceBinding(ctx, tx, target, ServiceRolloutActionAbort, previous.id, previous.id, reason)
	if err != nil {
		return target, err
	}
	previousID := previous.id
	now := time.Now().UTC()
	var restoredAt pgtype.Timestamptz
	if target.ServiceRolloutHandoff.abortRoutingStarted() {
		restoredAt = pgtype.Timestamptz{Time: now, Valid: true}
	}
	q := sqlc.New()
	if previousID != "" {
		previousUUID, parseErr := operationUUID(previousID)
		if parseErr != nil {
			return Deployment{}, parseErr
		}
		if err := q.ClearServiceRolloutPredecessorPin(ctx, tx, previousUUID); err != nil {
			return Deployment{}, fmt.Errorf("state: abort service rollout clear predecessor pin: %w", err)
		}
	}
	for _, row := range rows {
		if row.id == id {
			continue
		}
		traffic := int32(0)
		var promotion pgtype.Timestamptz
		if row.id == previousID {
			traffic = 100
			promotion = restoredAt
		}
		deploymentID, parseErr := operationUUID(row.id)
		if parseErr != nil {
			return Deployment{}, parseErr
		}
		if _, err := q.SetRetainedServiceRolloutSiblingTraffic(ctx, tx, sqlc.SetRetainedServiceRolloutSiblingTrafficParams{
			DeploymentID: deploymentID, TrafficPercent: traffic, PromotionAt: promotion}); err != nil {
			return Deployment{}, fmt.Errorf("state: abort service rollout sibling %s: %w", row.id, err)
		}
	}
	handoff := target.ServiceRolloutHandoff
	handoff.Action = ServiceRolloutActionAbort
	handoff.Phase = ServiceRolloutPhaseComplete
	handoff.Reason = reason
	handoff.LastError = ""
	handoff.UpdatedAt = &now
	handoff.CompletedAt = &now
	handoffJSON, err := json.Marshal(handoff)
	if err != nil {
		return Deployment{}, fmt.Errorf("state: abort service rollout encode handoff: %w", err)
	}
	targetID, err := operationUUID(target.ID)
	if err != nil {
		return Deployment{}, err
	}
	status, err := q.FinalizeRetainedServiceRolloutAbortTarget(ctx, tx, sqlc.FinalizeRetainedServiceRolloutAbortTargetParams{
		DeploymentID: targetID, AbortedAt: pgtype.Timestamptz{Time: now, Valid: true}, Reason: reason, Handoff: handoffJSON})
	if err != nil {
		return Deployment{}, fmt.Errorf("state: abort service rollout update: %w", err)
	}
	target.Status = DeploymentStatus(status)
	target.TrafficPercent = 0
	target.RolloutState = "aborted"
	target.RolloutCompletedAt = nil
	target.RolloutAbortedAt = &now
	target.RolloutAbortedReason = reason
	target.ServiceRolloutHandoff = handoff
	if err := tx.Commit(ctx); err != nil {
		return Deployment{}, fmt.Errorf("state: abort service rollout commit: %w", err)
	}
	return target, nil
}
