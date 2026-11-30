package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	publishdb "github.com/onebox-faas/faas/pkg/state/responsecachepublicationdb"
)

func cachePreparationParams(app, deployment, version string) (publishdb.CachePreparationBaselineParams, error) {
	appID, appErr := parsePgUUID(app)
	deploymentID, deploymentErr := parsePgUUID(deployment)
	plan, timeErr := time.Parse(time.RFC3339Nano, version)
	if appErr != nil || deploymentErr != nil || timeErr != nil {
		return publishdb.CachePreparationBaselineParams{}, ErrInvalidArgument
	}
	return publishdb.CachePreparationBaselineParams{AppID: appID, DeploymentID: deploymentID, PlanUpdatedAt: pgtypeFromTime(plan)}, nil
}

func (s *PgStore) GetCachePreparationBaseline(ctx context.Context, app, deployment, version string) (int64, error) {
	params, err := cachePreparationParams(app, deployment, version)
	if err != nil {
		return 0, err
	}
	baseline, err := publishdb.New().CachePreparationBaseline(ctx, s.pool, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrConflict
	}
	return baseline, err
}

func (s *PgStore) GetCanaryCachePreparationBaseline(ctx context.Context, app, deployment, version, attempt string, step int) (int64, error) {
	params, err := cachePreparationParams(app, deployment, version)
	if err != nil {
		return 0, err
	}
	claim, err := parsePgUUID(attempt)
	if err != nil || step < 0 {
		return 0, ErrInvalidArgument
	}
	revision, err := publishdb.New().CanaryCachePreparationBaseline(ctx, s.pool, publishdb.CanaryCachePreparationBaselineParams{
		AppID: params.AppID, DeploymentID: params.DeploymentID, PlanUpdatedAt: params.PlanUpdatedAt,
		AttemptID: claim, Step: int32(step),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrConflict
	}
	return revision, err
}

func (s *PgStore) GetCachePreparationExpiry(ctx context.Context, app, deployment, version string) (time.Time, error) {
	params, err := cachePreparationParams(app, deployment, version)
	if err != nil {
		return time.Time{}, err
	}
	until, err := publishdb.New().GetCachePreparationExpiry(ctx, s.pool, publishdb.GetCachePreparationExpiryParams(params))
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	return until.Time, err
}

func (s *PgStore) SaveCachePreparation(ctx context.Context, app, deployment, version string, baseline int64, payload []byte, expires time.Time, promotionOnly bool, staging ...CacheStageIdentity) (time.Time, error) {
	params, err := cachePreparationParams(app, deployment, version)
	if err != nil || len(payload) == 0 || len(payload) > CachePublicationBatchMaxPayloadBytes || expires.After(time.Now().Add(api.CachePreparationMaxAge)) {
		return time.Time{}, ErrInvalidArgument
	}
	var stageID, attemptID, scheduleID pgtype.UUID
	var canaryStep *int
	if len(staging) > 1 || !promotionOnly && len(staging) > 0 {
		return time.Time{}, ErrInvalidArgument
	}
	if len(staging) == 1 {
		id, stageErr := parsePgUUID(staging[0].StageID)
		attempt, attemptErr := parsePgUUID(staging[0].AttemptID)
		if stageErr != nil || attemptErr != nil {
			return time.Time{}, ErrInvalidArgument
		}
		stageID, attemptID = id, attempt
		canaryStep = staging[0].CanaryStep
		if canaryStep != nil && (*canaryStep < 0 || staging[0].ScheduleID != "") {
			return time.Time{}, ErrInvalidArgument
		}
		if staging[0].ScheduleID != "" {
			scheduleID, err = parsePgUUID(staging[0].ScheduleID)
			if err != nil {
				return time.Time{}, ErrInvalidArgument
			}
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := publishdb.New()
	if err := q.LockCachePublicationApp(ctx, tx, app); err != nil {
		return time.Time{}, err
	}
	if _, err := q.LockCacheDeployApp(ctx, tx, params.AppID); err != nil {
		return time.Time{}, mapErr(err)
	}
	if scheduleID.Valid {
		_, err := q.LockScheduledCachePreparation(ctx, tx, publishdb.LockScheduledCachePreparationParams{
			ScheduleID: scheduleID, AppID: params.AppID, DeploymentID: params.DeploymentID,
			PlanVersion: version, ClaimID: attemptID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return time.Time{}, ErrConflict
		}
		if err != nil {
			return time.Time{}, err
		}
	}
	if err := q.LockCachePublicationLedger(ctx, tx); err != nil {
		return time.Time{}, err
	}
	var current int64
	if canaryStep == nil {
		current, err = q.CachePreparationBaseline(ctx, tx, params)
	} else {
		current, err = q.CanaryCachePreparationBaseline(ctx, tx, publishdb.CanaryCachePreparationBaselineParams{
			AppID: params.AppID, DeploymentID: params.DeploymentID, PlanUpdatedAt: params.PlanUpdatedAt,
			AttemptID: attemptID, Step: int32(*canaryStep),
		})
	}
	if errors.Is(err, pgx.ErrNoRows) || err == nil && current != baseline {
		return time.Time{}, ErrConflict
	}
	if err != nil {
		return time.Time{}, err
	}
	if !expires.After(time.Now().Add(10 * time.Second)) {
		return time.Time{}, nil
	}
	saved, err := q.SaveCachePreparation(ctx, tx, publishdb.SaveCachePreparationParams{
		AppID: params.AppID, DeploymentID: params.DeploymentID, PlanUpdatedAt: params.PlanUpdatedAt,
		BaselineRevision: baseline, ExpiresAt: pgtypeFromTime(expires), Payload: payload, PromotionOnly: promotionOnly, EdgeStageID: stageID, EdgeAttemptID: attemptID,
		ScheduledReleaseID: scheduleID,
	})
	if err != nil {
		return time.Time{}, err
	}
	return saved.ExpiresAt.Time, tx.Commit(ctx)
}

func activateCachePreparation(ctx context.Context, q *publishdb.Queries, tx pgx.Tx, target publishdb.NextCacheDeployTargetRow, p ResponseCachePublication, expectedExpiry time.Time, expectedStage string) (bool, error) {
	if err := q.LockCachePublicationLedger(ctx, tx); err != nil {
		return false, err
	}
	prep, err := q.GetPendingCachePreparation(ctx, tx, publishdb.GetPendingCachePreparationParams{
		AppID: target.AppID, DeploymentID: target.DeploymentID, PlanUpdatedAt: target.UpdatedAt, PromotionOnly: !expectedExpiry.IsZero(),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !expectedExpiry.IsZero() && (!prep.ExpiresAt.Time.Equal(expectedExpiry) || uuidString(prep.EdgeStageID) != expectedStage) {
		return false, nil
	}
	if err := cachePublicationRoutesCurrent(ctx, q, tx, target.AppID, p); err != nil {
		if errors.Is(err, ErrConflict) {
			return false, nil
		}
		return false, err
	}
	id, _ := parsePgUUID(p.ID)
	revision, err := q.AllocateCachePublicationRevision(ctx, tx, publishdb.AllocateCachePublicationRevisionParams{
		AppID: target.AppID, PathGlob: p.Path,
	})
	if err != nil {
		return false, err
	}
	affected, err := q.ActivateCachePreparation(ctx, tx, publishdb.ActivateCachePreparationParams{
		PublicationID: id, Revision: revision, Payload: prep.Payload, ExpiresAt: prep.ExpiresAt,
	})
	if err != nil {
		return false, err
	}
	if affected != 1 {
		return false, ErrPreparedCachePromotion
	}
	if err := q.ConsumeCachePreparation(ctx, tx, publishdb.ConsumeCachePreparationParams{
		ID: prep.ID, PublicationID: id, CutoverAt: target.CutoverAt,
	}); err != nil {
		return false, err
	}
	return true, q.DropSupersededCachePublicationBodies(ctx, tx, publishdb.DropSupersededCachePublicationBodiesParams{
		AppID: target.AppID, Host: p.Host, Revision: revision,
	})
}

func lockPreparedCachePromotion(ctx context.Context, tx pgx.Tx, app string) error {
	appID, err := parsePgUUID(app)
	if err != nil {
		return ErrPreparedCachePromotion
	}
	return publishdb.New().LockCachePublicationApp(ctx, tx, uuidString(appID))
}

func dropPendingCachePreparation(ctx context.Context, tx pgx.Tx, deployment Deployment) error {
	return publishdb.New().DropPendingCachePreparation(ctx, tx, publishdb.DropPendingCachePreparationParams{
		AppID: mustPgUUID(deployment.AppID), DeploymentID: mustPgUUID(deployment.ID),
	})
}

// Traffic and publication become visible together. Any failure rolls back
// both, including a concurrent purge, plan change or unsupported gateway.
func publishPreparedCacheWithPromotion(ctx context.Context, tx pgx.Tx, deployment Deployment, fence PreparedCacheFence) error {
	params, err := cachePreparationParams(deployment.AppID, deployment.ID, fence.PlanVersion)
	if err != nil || fence.ExpiresAt.IsZero() || fence.StageID == "" || deployment.TrafficPercent != 100 {
		return ErrPreparedCachePromotion
	}
	q := publishdb.New()
	if err := q.LockCachePublicationLedger(ctx, tx); err != nil {
		return err
	}
	cutover, err := q.GetPreparedPromotionCutover(ctx, tx, publishdb.GetPreparedPromotionCutoverParams(params))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPreparedCachePromotion
	}
	if err != nil {
		return err
	}
	saved, err := q.GetCacheDeployPlan(ctx, tx, params.AppID)
	if err != nil {
		return mapErr(err)
	}
	plan, routes, err := cacheDeployPlan(saved)
	if err != nil {
		return err
	}
	progress, err := readCachePublicationFleetProgress(ctx, q, tx)
	if err != nil {
		return err
	}
	if !progress.Ready || !progress.PreparedReady || !progress.GroupReady && len(routes) > 1 {
		return ErrPreparedCachePromotion
	}
	if err := q.LockCacheStagingTopology(ctx, tx); err != nil {
		return err
	}
	if err := q.LockCacheStagingGatewayEpochs(ctx, tx); err != nil {
		return err
	}
	readiness, err := readCacheStagingProgress(ctx, q, tx, deployment.AppID, deployment.ID, fence.StageID, false)
	if err != nil {
		return err
	}
	if !readiness.AllReady() {
		return ErrPreparedCachePromotion
	}
	p, err := insertResponseCachePublication(ctx, tx, ResponseCachePublication{
		AppID: deployment.AppID, TargetDeploymentID: deployment.ID, DeployPlanUpdatedAt: params.PlanUpdatedAt.Time, CutoverAt: cutover.Time,
		Host: plan.Host, AllowWake: plan.AllowWake, RetainPrevious: plan.RetainPrevious,
		RuleID: routes[0].RuleID, Path: routes[0].Path, RuleUpdatedAt: routes[0].RuleUpdatedAt, AdditionalRoutes: routes[1:],
	})
	if errors.Is(err, ErrConflict) {
		return ErrPreparedCachePromotion
	}
	if err != nil {
		return err
	}
	target := publishdb.NextCacheDeployTargetRow{AppID: params.AppID, DeploymentID: params.DeploymentID,
		UpdatedAt: params.PlanUpdatedAt, CutoverAt: cutover}
	applied, err := activateCachePreparation(ctx, q, tx, target, p, fence.ExpiresAt, fence.StageID)
	if err != nil {
		return err
	}
	if !applied {
		return ErrPreparedCachePromotion
	}
	return nil
}
