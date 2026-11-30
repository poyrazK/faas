package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *PgStore) ListScheduledCachePrestages(ctx context.Context, now time.Time, limit int) ([]ScheduledRelease, error) {
	rows, err := sqlc.New().ListScheduledCachePrestages(ctx, s.pool, sqlc.ListScheduledCachePrestagesParams{
		Now: pgTimestamptzUTC(now), WindowEnd: pgTimestamptzUTC(now.Add(api.ScheduledCachePrestageLead)), MaxRows: int32(limit),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ScheduledRelease, 0, len(rows))
	for _, row := range rows {
		out = append(out, scheduledReleaseFromRow(row.ScheduledRelease, row.Revision))
	}
	return out, nil
}

func (s *PgStore) ClaimScheduledCachePrestage(ctx context.Context, scheduleID, claimID string, now time.Time) (bool, error) {
	count, err := sqlc.New().ClaimScheduledCachePrestage(ctx, s.pool, sqlc.ClaimScheduledCachePrestageParams{
		ID: mustPgUUID(scheduleID), ClaimID: mustPgUUID(claimID), Now: pgTimestamptzUTC(now),
		WindowEnd: pgTimestamptzUTC(now.Add(api.ScheduledCachePrestageLead)),
	})
	return count == 1, err
}

func (s *PgStore) ReadScheduledCacheStage(ctx context.Context, sr ScheduledRelease) (ScheduledCacheStage, error) {
	row, err := sqlc.New().ReadScheduledCacheStage(ctx, s.pool, mustPgUUID(sr.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ScheduledCacheStage{}, nil
	}
	if err != nil {
		return ScheduledCacheStage{}, mapErr(err)
	}
	id := pgUUIDString(row.EdgeStageID)
	progress, err := s.ReadCacheStagingProgress(ctx, sr.AppID, sr.DeploymentID, id, false)
	if err != nil {
		return ScheduledCacheStage{}, err
	}
	return ScheduledCacheStage{
		Fence:    PreparedCacheFence{StageID: id, PlanVersion: row.CachePlanVersion, ExpiresAt: row.ExpiresAt.Time},
		Progress: progress, Prestaged: row.Prestaged,
	}, nil
}

func (s *PgStore) RecordScheduledCacheCutoverDelay(ctx context.Context, scheduleID, reason string) error {
	return sqlc.New().RecordScheduledCacheCutoverDelay(ctx, s.pool, sqlc.RecordScheduledCacheCutoverDelayParams{
		ID: mustPgUUID(scheduleID), Reason: reason,
	})
}
