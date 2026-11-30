package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	publishdb "github.com/onebox-faas/faas/pkg/state/responsecachepublicationdb"
)

var (
	ErrCanaryCachePreparing   = errors.New("state: final canary cache preparation is pending")
	ErrCanaryCacheHoldChanged = errors.New("state: final canary cache hold changed")
)

type CanaryCacheHeldError struct{ Detail string }

func (e *CanaryCacheHeldError) Error() string { return e.Detail }

type CanaryCacheWork struct {
	AppID, DeploymentID, AttemptID, PlanVersion string
	Step                                        int
}

func (s *PgStore) ClaimCanaryCachePreparation(ctx context.Context) (CanaryCacheWork, error) {
	row, err := publishdb.New().ClaimCanaryCachePreparation(ctx, s.pool, mustPgUUID(uuid.NewString()))
	if err != nil {
		return CanaryCacheWork{}, mapErr(err)
	}
	return CanaryCacheWork{
		AppID: pgUUIDString(row.AppID), DeploymentID: pgUUIDString(row.DeploymentID), AttemptID: pgUUIDString(row.AttemptID),
		Step: int(row.Step), PlanVersion: row.PlanUpdatedAt.Time.UTC().Format(time.RFC3339Nano),
	}, nil
}

func (s *PgStore) FinishCanaryCachePreparation(ctx context.Context, work CanaryCacheWork, fence PreparedCacheFence, detail string) error {
	params := publishdb.FinishCanaryCachePreparationParams{
		DeploymentID: mustPgUUID(work.DeploymentID), AttemptID: mustPgUUID(work.AttemptID), Result: "failed", Detail: detail,
	}
	if detail == "" {
		params.Result = "ready"
		params.StageID = mustPgUUID(fence.StageID)
		params.FreshUntil = pgtypeFromTime(fence.ExpiresAt)
	}
	_, err := publishdb.New().FinishCanaryCachePreparation(ctx, s.pool, params)
	return err
}

func (s *PgStore) CanaryCachePreparation(ctx context.Context, dep Deployment) (*api.CanaryCachePreparation, error) {
	row, err := publishdb.New().ReadCanaryCachePreparation(ctx, s.pool, mustPgUUID(dep.ID))
	if err != nil {
		return nil, mapErr(err)
	}
	view := canaryCacheView(row)
	if view.CutoverAt == nil && (dep.Status != DeployLive || dep.CanaryStep != int(row.Step) ||
		(dep.RolloutState != "pending" && dep.RolloutState != "rolling_out")) {
		view.State, view.Detail, view.HoldID = "cancelled", "", ""
	}
	return &view, nil
}

func canaryCacheView(row publishdb.CanaryCachePreparation) api.CanaryCachePreparation {
	view := api.CanaryCachePreparation{
		State: row.State, Policy: row.Policy, Detail: row.Detail, RequestedAt: row.RequestedAt.Time, Prestaged: row.Prestaged,
	}
	if row.ChecksPassedAt.Valid {
		view.ChecksPassedAt = &row.ChecksPassedAt.Time
	}
	if row.ReadyAt.Valid {
		view.ReadyAt = &row.ReadyAt.Time
	}
	if row.CutoverAt.Valid {
		view.CutoverAt = &row.CutoverAt.Time
	}
	if row.FreshUntil.Valid {
		view.FreshUntil = &row.FreshUntil.Time
	}
	if row.HeldAt.Valid {
		view.HeldAt = &row.HeldAt.Time
	}
	if row.RecoveryAt.Valid {
		view.RecoveryAt = &row.RecoveryAt.Time
		view.RecoveryAction = row.RecoveryAction
		view.RecoveryActor = row.RecoveryActor
	}
	if row.State == "failed" && !row.Prestaged && row.Policy == api.CanaryCachePolicyHold && row.RecoveryAction != api.CanaryCacheRecoveryRefresh {
		view.HoldID = pgUUIDString(row.AttemptID)
	}
	return view
}

// Take the cache advisory lock before any app or deployment row locks.
func lockCanaryCachePromotion(ctx context.Context, tx pgx.Tx, id string, expectedStep int) error {
	var appID string
	err := tx.QueryRow(ctx, `SELECT app_id::text FROM deployments
		WHERE id = $1 AND canary_total_steps >= 2 AND canary_total_steps - 2 = $2
		  AND coalesce(nullif(scope, ''), 'default') IN ('default', 'production')`, id, expectedStep).Scan(&appID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return lockPreparedCachePromotion(ctx, tx, appID)
}

// pgCanaryCacheCutover runs after traffic guards have accepted the last step.
// Commit a queued preparation before returning pending, so no network I/O
// holds traffic or safety-lease locks.
func pgCanaryCacheCutover(ctx context.Context, tx pgx.Tx, dep Deployment, params CanaryAdvanceParams, at time.Time) (publishdb.CanaryCachePreparation, error) {
	q := publishdb.New()
	none := publishdb.CanaryCachePreparation{}
	noPlan := func() (publishdb.CanaryCachePreparation, error) {
		if params.CacheRecovery != nil {
			return none, ErrCanaryCacheHoldChanged
		}
		return none, nil
	}
	if !IsProductionRoutingScope(dep.Scope) || dep.CanaryStep != dep.CanaryTotalSteps-2 ||
		dep.TrafficPercent <= 0 || dep.TrafficPercent >= 100 {
		return noPlan()
	}
	plan, err := q.GetCacheDeployPlan(ctx, tx, mustPgUUID(dep.AppID))
	if errors.Is(err, pgx.ErrNoRows) || err == nil && plan.CanaryPreparationPolicy == "" {
		return noPlan()
	}
	if err != nil {
		return none, err
	}
	row, err := q.LockCanaryCachePreparation(ctx, tx, mustPgUUID(dep.ID))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return none, err
	}
	current := err == nil && int(row.Step) == dep.CanaryStep && row.PlanUpdatedAt.Time.Equal(plan.UpdatedAt.Time) &&
		row.Policy == plan.CanaryPreparationPolicy
	hold := current && row.State == "failed" && !row.Prestaged && row.Policy == api.CanaryCachePolicyHold
	queue := publishdb.QueueCanaryCachePreparationParams{
		DeploymentID: mustPgUUID(dep.ID), AppID: mustPgUUID(dep.AppID), Step: int32(dep.CanaryStep),
		PlanUpdatedAt: plan.UpdatedAt, Policy: plan.CanaryPreparationPolicy, ChecksPassedAt: pgtypeFromTime(at),
	}
	if recovery := params.CacheRecovery; recovery != nil {
		if !hold || row.RecoveryAction == api.CanaryCacheRecoveryRefresh || recovery.HoldID != pgUUIDString(row.AttemptID) {
			return none, ErrCanaryCacheHoldChanged
		}
		switch recovery.Action {
		case api.CanaryCacheRecoveryRetry:
			if _, err := q.QueueCanaryCachePreparation(ctx, tx, queue); err != nil {
				return none, err
			}
		case api.CanaryCacheRecoveryRefresh:
			// Only lease-bound progression can apply this choice, after its normal health evaluation.
		default:
			return none, ErrInvalidArgument
		}
		return q.ChooseCanaryCacheRecovery(ctx, tx, publishdb.ChooseCanaryCacheRecoveryParams{
			DeploymentID: row.DeploymentID, Action: recovery.Action, Actor: params.Audit.Actor,
		})
	}
	// Replace an unsuccessful or expiring speculative batch with one guarded
	// capture. Only failures of the guarded capture apply the hold policy.
	needsFreshCapture := row.Prestaged && (row.State == "failed" ||
		row.State == "ready" && !row.FreshUntil.Time.After(at.Add(api.CachePreparationMinRemaining)))
	if !current || needsFreshCapture || (params.RetryCachePreparation && hold && row.RecoveryAction != api.CanaryCacheRecoveryRefresh) {
		if _, err := q.QueueCanaryCachePreparation(ctx, tx, queue); err != nil {
			return none, err
		}
		return none, ErrCanaryCachePreparing
	}
	if !row.ChecksPassedAt.Valid {
		row, err = q.MarkCanaryCacheChecksPassed(ctx, tx, publishdb.MarkCanaryCacheChecksPassedParams{
			DeploymentID: row.DeploymentID, ChecksPassedAt: pgtypeFromTime(at),
		})
		if err != nil {
			return none, err
		}
	}
	switch row.State {
	case "ready":
		return row, nil
	case "failed":
		if row.Policy == api.CanaryCachePolicyRegularRefresh {
			return row, nil
		}
		if row.RecoveryAction == api.CanaryCacheRecoveryRefresh {
			if params.RequireSafeReleaseLease {
				return row, nil
			}
			return none, ErrCanaryCachePreparing
		}
		return none, &CanaryCacheHeldError{Detail: row.Detail}
	default:
		return none, ErrCanaryCachePreparing
	}
}

func (s *PgStore) finishCanaryCacheCutover(ctx context.Context, tx pgx.Tx, dep Deployment, row publishdb.CanaryCachePreparation, at time.Time) (*api.CanaryCachePreparation, error) {
	if !row.DeploymentID.Valid {
		return nil, nil
	}
	q := publishdb.New()
	if row.State == "ready" {
		owned, err := q.CanaryCacheStageOwned(ctx, tx, publishdb.CanaryCacheStageOwnedParams{
			AppID: row.AppID, DeploymentID: row.DeploymentID, AttemptID: row.AttemptID, StageID: row.StageID,
		})
		if err == nil && owned {
			err = publishPreparedCacheWithPromotion(ctx, tx, dep, PreparedCacheFence{
				StageID: pgUUIDString(row.StageID), PlanVersion: row.PlanUpdatedAt.Time.UTC().Format(time.RFC3339Nano),
				ExpiresAt: row.FreshUntil.Time,
			})
		} else if err == nil {
			err = ErrPreparedCachePromotion
		}
		if errors.Is(err, ErrPreparedCachePromotion) {
			// The private batch changed after capture. Roll back all traffic
			// writes before recording the failure for the next guarded attempt.
			if err := tx.Rollback(ctx); err != nil {
				return nil, err
			}
			detail := "The saved cache batch changed before promotion. Retry to prepare the current responses."
			now := time.Now()
			if !row.FreshUntil.Time.After(now.Add(api.CachePreparationMinRemaining)) {
				detail = api.CanaryCacheExpiryDetail(row.FreshUntil.Time, now)
			} else if progress, readErr := s.ReadCacheStagingProgress(ctx, dep.AppID, dep.ID, pgUUIDString(row.StageID), false); readErr == nil && progress.Prepared && !progress.AllReady() {
				detail = fmt.Sprintf("%d of %d serving gateways confirmed readiness at cutover.", progress.ReadyGateways, progress.ServingGateways)
			}
			if row.Prestaged {
				_, err := q.RestartInvalidatedCanaryCachePrestage(ctx, s.pool, publishdb.RestartInvalidatedCanaryCachePrestageParams{
					DeploymentID: row.DeploymentID, AttemptID: row.AttemptID, Detail: detail, ChecksPassedAt: row.ChecksPassedAt,
				})
				if err != nil {
					return nil, fmt.Errorf("restart invalidated canary cache prestage: %w", err)
				}
				return nil, ErrCanaryCachePreparing
			}
			if err := q.InvalidateReadyCanaryCachePreparation(ctx, s.pool, publishdb.InvalidateReadyCanaryCachePreparationParams{
				DeploymentID: row.DeploymentID, AttemptID: row.AttemptID, Detail: detail,
			}); err != nil {
				return nil, fmt.Errorf("record invalidated canary cache preparation: %w", err)
			}
			return nil, ErrCanaryCachePreparing
		}
		if err != nil {
			return nil, err
		}
		row.State = "prepared"
	} else {
		if err := dropPendingCachePreparation(ctx, tx, dep); err != nil {
			return nil, err
		}
		row.State = "regular_refresh"
	}
	row.CutoverAt = pgtype.Timestamptz{Time: at, Valid: true}
	if err := q.CompleteCanaryCacheCutover(ctx, tx, publishdb.CompleteCanaryCacheCutoverParams{
		DeploymentID: row.DeploymentID, Result: row.State, CutoverAt: row.CutoverAt,
	}); err != nil {
		return nil, err
	}
	view := canaryCacheView(row)
	return &view, nil
}
