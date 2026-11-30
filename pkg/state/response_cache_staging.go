package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	publishdb "github.com/onebox-faas/faas/pkg/state/responsecachepublicationdb"
)

type CacheStageIdentity struct {
	CanaryStep *int
	StageID    string
	AttemptID  string
	ScheduleID string
}

type CacheStage struct {
	ID, AppID, DeploymentID string
	ExpiresAt               time.Time
	Payload                 []byte
}

func (s *PgStore) ReadCacheStagingProgress(ctx context.Context, app, deployment, identity string, byAttempt bool) (api.CacheStagingProgress, error) {
	return readCacheStagingProgress(ctx, publishdb.New(), s.pool, app, deployment, identity, byAttempt)
}

func readCacheStagingProgress(ctx context.Context, q *publishdb.Queries, db publishdb.DBTX, app, deployment, identity string, byAttempt bool) (api.CacheStagingProgress, error) {
	appID, aErr := parsePgUUID(app)
	deploymentID, dErr := parsePgUUID(deployment)
	id, iErr := parsePgUUID(identity)
	if aErr != nil || dErr != nil || iErr != nil {
		return api.CacheStagingProgress{}, ErrInvalidArgument
	}
	row, err := q.ReadCacheStagingProgress(ctx, db, publishdb.ReadCacheStagingProgressParams{
		AppID: appID, DeploymentID: deploymentID, Identity: id, ByAttempt: byAttempt,
		FreshnessSeconds: api.TrafficRuntimeObservationFreshness.Seconds(),
	})
	return api.CacheStagingProgress{Prepared: row.Prepared, ReadyGateways: int(row.ReadyGateways), ServingGateways: int(row.ServingGateways)}, err
}

func (s *PgStore) ListPendingCacheStages(ctx context.Context, epoch GatewayTrafficEpoch) ([]CacheStage, error) {
	boot, err := parsePgUUID(epoch.BootID)
	if err != nil || epoch.Generation <= 0 || epoch.NodeName == "" {
		return nil, ErrInvalidArgument
	}
	rows, err := publishdb.New().ListPendingCacheStages(ctx, s.pool, publishdb.ListPendingCacheStagesParams{
		NodeName: epoch.NodeName, Generation: epoch.Generation, BootID: boot,
	})
	if err != nil {
		return nil, err
	}
	stages := make([]CacheStage, 0, len(rows))
	for _, row := range rows {
		stages = append(stages, CacheStage{ID: uuidString(row.EdgeStageID), AppID: uuidString(row.AppID),
			DeploymentID: uuidString(row.DeploymentID), ExpiresAt: row.ExpiresAt.Time, Payload: row.Payload})
	}
	return stages, nil
}

func (s *PgStore) AcknowledgeCacheStage(ctx context.Context, epoch GatewayTrafficEpoch, stage CacheStage) error {
	boot, bErr := parsePgUUID(epoch.BootID)
	appID, aErr := parsePgUUID(stage.AppID)
	stageID, sErr := parsePgUUID(stage.ID)
	if bErr != nil || aErr != nil || sErr != nil || epoch.Generation <= 0 || epoch.NodeName == "" {
		return ErrInvalidArgument
	}
	return publishdb.New().AcknowledgeCacheStage(ctx, s.pool, publishdb.AcknowledgeCacheStageParams{
		NodeName: epoch.NodeName, Generation: epoch.Generation, BootID: boot, AppID: appID, StageID: stageID,
	})
}

func (s *PgStore) ReadCommittedCacheStage(ctx context.Context, app, deployment, stage string, revision int64) ([]byte, error) {
	appID, aErr := parsePgUUID(app)
	deploymentID, dErr := parsePgUUID(deployment)
	stageID, sErr := parsePgUUID(stage)
	if aErr != nil || dErr != nil || sErr != nil || revision <= 0 {
		return nil, ErrInvalidArgument
	}
	payload, err := publishdb.New().ReadCommittedCacheStage(ctx, s.pool, publishdb.ReadCommittedCacheStageParams{
		AppID: appID, DeploymentID: deploymentID, StageID: stageID, Revision: revision,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return payload, err
}
