package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	publishdb "github.com/onebox-faas/faas/pkg/state/responsecachepublicationdb"
)

func cacheDeployPlan(row publishdb.ResponseCacheDeployPlan) (api.CacheDeployPlan, []ResponseCachePublicationRoute, error) {
	var routes []ResponseCachePublicationRoute
	if err := json.Unmarshal(row.Routes, &routes); err != nil {
		return api.CacheDeployPlan{}, nil, err
	}
	if len(routes) < 1 || len(routes) > api.CacheRefreshMaxRoutes {
		return api.CacheDeployPlan{}, nil, ErrInvalidArgument
	}
	plan := api.CacheDeployPlan{Version: row.UpdatedAt.Time.UTC().Format(time.RFC3339Nano), Enabled: true, Host: row.Host, AllowWake: row.AllowWake, RetainPrevious: row.RetainPrevious, RefillAfterWake: row.RefillAfterWake, NotificationChannelIDs: pgUUIDStrings(row.NotificationChannelIds), CanaryPreparationPolicy: row.CanaryPreparationPolicy}
	plan.WakeRefillEnabledAt = row.WakeRefillEnabledAt.Time
	if len(row.WakeRefillControls) > 0 {
		if err := json.Unmarshal(row.WakeRefillControls, &plan.WakeRefillControls); err != nil {
			return api.CacheDeployPlan{}, nil, err
		}
	}
	for _, route := range routes {
		plan.RuleIDs = append(plan.RuleIDs, route.RuleID)
	}
	return plan, routes, nil
}

func (s *PgStore) GetCacheDeployPlan(ctx context.Context, app string) (api.CacheDeployPlan, error) {
	plan, _, err := s.GetCacheDeployPlanSnapshot(ctx, app)
	return plan, err
}

func (s *PgStore) GetCacheDeployPlanSnapshot(ctx context.Context, app string) (api.CacheDeployPlan, []ResponseCachePublicationRoute, error) {
	appID, err := parsePgUUID(app)
	if err != nil {
		return api.CacheDeployPlan{}, nil, ErrInvalidArgument
	}
	row, err := publishdb.New().GetCacheDeployPlan(ctx, s.pool, appID)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.CacheDeployPlan{}, nil, nil
	}
	if err != nil {
		return api.CacheDeployPlan{}, nil, err
	}
	return cacheDeployPlan(row)
}

func (s *PgStore) SaveCacheDeployPlan(ctx context.Context, app string, plan api.CacheDeployPlan, routes []ResponseCachePublicationRoute) error {
	appID, err := parsePgUUID(app)
	if err != nil || plan.Enabled && (len(routes) < 1 || len(routes) > api.CacheRefreshMaxRoutes || len(plan.NotificationChannelIDs) > api.ReleaseApprovalNotifyChannelsMax) {
		return ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := publishdb.New()
	if _, err := q.LockCacheDeployApp(ctx, tx, appID); err != nil {
		return mapErr(err)
	}
	if plan.Enabled {
		data, err := json.Marshal(routes)
		if err != nil {
			return err
		}
		channels := make([]pgtype.UUID, 0, len(plan.NotificationChannelIDs))
		for _, value := range plan.NotificationChannelIDs {
			id, err := parsePgUUID(value)
			if err != nil {
				return ErrInvalidArgument
			}
			channels = append(channels, id)
		}
		if _, err := q.SetCacheDeployPlan(ctx, tx, publishdb.SetCacheDeployPlanParams{
			AppID: appID, Host: plan.Host, Routes: data, AllowWake: plan.AllowWake, RetainPrevious: plan.RetainPrevious, RefillAfterWake: plan.RefillAfterWake, NotificationChannelIds: channels, CanaryPreparationPolicy: plan.CanaryPreparationPolicy,
		}); err != nil {
			return err
		}
	} else if err := q.DeleteCacheDeployPlan(ctx, tx, appID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// QueueCacheDeployPublication discovers committed production cutovers. The
// transaction lock and unique cutover receipts make repeated ticks safe
// across gateways. Enabling a plan starts with the next cutover.
func (s *PgStore) QueueCacheDeployPublication(ctx context.Context) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := publishdb.New()
	if locked, err := q.TryLockCacheDeployAdmission(ctx, tx); err != nil || !locked {
		return err
	}
	if err := q.RequeueExpiredRollbackCacheSnapshots(ctx, tx); err != nil {
		return err
	}
	if err := q.CloseObsoleteCacheDeployPublications(ctx, tx); err != nil {
		return err
	}
	progress, err := readCachePublicationFleetProgress(ctx, q, tx)
	if err != nil {
		return err
	}
	if !progress.Ready {
		return tx.Commit(ctx)
	}
	rollback, err := q.NextRollbackCacheTarget(ctx, tx, progress.GroupReady)
	target := publishdb.NextCacheDeployTargetRow{
		AppID: rollback.AppID, DeploymentID: rollback.DeploymentID, UpdatedAt: rollback.UpdatedAt, CutoverAt: rollback.CutoverAt,
	}
	if errors.Is(err, pgx.ErrNoRows) {
		target, err = q.NextCacheDeployTarget(ctx, tx, progress.GroupReady)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}
	app := uuidString(target.AppID)
	if err := q.LockCachePublicationApp(ctx, tx, app); err != nil {
		return err
	}
	if _, err := q.LockCacheDeployApp(ctx, tx, target.AppID); err != nil {
		return mapErr(err)
	}
	p := ResponseCachePublication{
		AppID: app, TargetDeploymentID: uuidString(target.DeploymentID), RollbackOperationID: uuidString(rollback.RollbackOperationID), DeployPlanUpdatedAt: target.UpdatedAt.Time, RetryOfReceiptID: uuidString(target.FallbackOf), CutoverAt: target.CutoverAt.Time,
	}
	if current, err := cacheDeployTargetCurrent(ctx, q, tx, p); err != nil {
		return err
	} else if !current {
		return tx.Commit(ctx)
	}
	saved, err := q.GetCacheDeployPlan(ctx, tx, target.AppID)
	if err != nil {
		return err
	}
	plan, routes, err := cacheDeployPlan(saved)
	if err != nil {
		return err
	}
	p.Host, p.AllowWake, p.RetainPrevious = plan.Host, plan.AllowWake, plan.RetainPrevious
	p.RuleID, p.Path, p.RuleUpdatedAt = routes[0].RuleID, routes[0].Path, routes[0].RuleUpdatedAt
	p.AdditionalRoutes = routes[1:]
	p, err = insertResponseCachePublication(ctx, tx, p)
	if err != nil && !errors.Is(err, ErrConflict) {
		return err
	}
	if err == nil && rollback.RollbackOperationID.Valid {
		if plan.RetainPrevious && progress.PreparedReady {
			if err := activateRollbackCacheSnapshot(ctx, q, tx, p, target.AppID, target.DeploymentID); err != nil {
				return err
			}
		}
	} else if err == nil && progress.PreparedReady && !target.FallbackOf.Valid {
		if _, err := activateCachePreparation(ctx, q, tx, target, p, time.Time{}, ""); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *PgStore) CacheDeployPublicationCurrent(ctx context.Context, p ResponseCachePublication) (bool, error) {
	return cacheDeployTargetCurrent(ctx, publishdb.New(), s.pool, p)
}

func cacheDeployTargetCurrent(ctx context.Context, q *publishdb.Queries, db publishdb.DBTX, p ResponseCachePublication) (bool, error) {
	app, appErr := parsePgUUID(p.AppID)
	deployment, deploymentErr := parsePgUUID(p.TargetDeploymentID)
	if appErr != nil || deploymentErr != nil {
		return false, ErrInvalidArgument
	}
	var rollbackID pgtype.UUID
	if p.RollbackOperationID != "" {
		var err error
		rollbackID, err = parsePgUUID(p.RollbackOperationID)
		if err != nil {
			return false, ErrInvalidArgument
		}
	}
	return q.CacheDeployTargetCurrent(ctx, db, publishdb.CacheDeployTargetCurrentParams{
		AppID: app, DeploymentID: deployment, PlanUpdatedAt: pgtypeFromTime(p.DeployPlanUpdatedAt), RollbackOperationID: rollbackID, CutoverAt: pgtypeFromTime(p.CutoverAt),
	})
}

func (s *PgStore) GetCacheDeploymentPublication(ctx context.Context, app, deployment string) (ResponseCachePublication, error) {
	return s.GetCacheDeploymentPublicationReceipt(ctx, app, deployment, "")
}

func (s *PgStore) GetCacheDeploymentPublicationReceipt(ctx context.Context, app, deployment, receipt string) (ResponseCachePublication, error) {
	params, err := cacheDeploymentPublicationParams(app, deployment, receipt)
	if err != nil {
		return ResponseCachePublication{}, err
	}
	q := publishdb.New()
	p, err := stateCachePublication(q.GetCacheDeploymentPublication(ctx, s.pool, params))
	if err != nil {
		return p, err
	}
	id, _ := parsePgUUID(p.ID)
	prepared, err := q.GetUsedCachePreparation(ctx, s.pool, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return p, err
	}
	if err == nil {
		p.PreparedAt, p.CutoverAt = prepared.PreparedAt.Time, prepared.CutoverAt.Time
	}
	err = nil
	if p.State == "failed" && p.TargetDeploymentID != "" {
		p.RetryAvailable, err = q.CacheDeployRetryAvailable(ctx, s.pool, id)
	}
	return p, err
}

func (s *PgStore) RetryCacheDeploymentPublication(ctx context.Context, app, deployment, receipt string) (ResponseCachePublication, error) {
	params, err := cacheDeploymentPublicationParams(app, deployment, receipt)
	if err != nil || !params.ReceiptID.Valid {
		return ResponseCachePublication{}, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ResponseCachePublication{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := publishdb.New()
	if err := q.LockCachePublicationApp(ctx, tx, app); err != nil {
		return ResponseCachePublication{}, err
	}
	if _, err := q.LockCacheDeployApp(ctx, tx, params.AppID); err != nil {
		return ResponseCachePublication{}, mapErr(err)
	}
	p, err := stateCachePublication(q.GetCacheDeploymentPublication(ctx, tx, params))
	if err != nil {
		return p, err
	}
	if current, err := cacheDeployTargetCurrent(ctx, q, tx, p); err != nil {
		return p, err
	} else if !current {
		return p, ErrConflict
	}
	retry, err := stateCachePublication(q.GetCacheDeploymentRetry(ctx, tx, params.ReceiptID))
	if !errors.Is(err, ErrNotFound) {
		return retry, err
	}
	if available, err := q.CacheDeployRetryAvailable(ctx, tx, params.ReceiptID); err != nil {
		return p, err
	} else if !available {
		return p, ErrConflict
	}
	saved, err := q.GetCacheDeployPlan(ctx, tx, params.AppID)
	if err != nil {
		return p, err
	}
	p.RetainPrevious = saved.RetainPrevious
	p.RetryOfReceiptID = p.ID
	retry, err = insertResponseCachePublication(ctx, tx, p)
	if err != nil {
		return retry, err
	}
	return retry, tx.Commit(ctx)
}

func cacheDeploymentPublicationParams(app, deployment, receipt string) (publishdb.GetCacheDeploymentPublicationParams, error) {
	appID, appErr := parsePgUUID(app)
	deploymentID, deploymentErr := parsePgUUID(deployment)
	if appErr != nil || deploymentErr != nil {
		return publishdb.GetCacheDeploymentPublicationParams{}, ErrInvalidArgument
	}
	params := publishdb.GetCacheDeploymentPublicationParams{AppID: appID, DeploymentID: deploymentID}
	if receipt != "" {
		id, err := parsePgUUID(receipt)
		if err != nil {
			return params, ErrInvalidArgument
		}
		params.ReceiptID = id
	}
	return params, nil
}
