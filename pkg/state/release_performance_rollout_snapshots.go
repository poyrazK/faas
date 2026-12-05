package state

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ReleasePerformanceRolloutStage struct {
	AppID, BaselineID, TargetID string
	Stage                       api.DebugCompareRolloutStage
}

type RolloutReleasePerformanceSnapshotStore interface {
	ListDueReleasePerformanceRolloutStages(ctx context.Context, since, readyBefore time.Time, after ReleasePerformanceRolloutStage, limit int32) ([]ReleasePerformanceRolloutStage, error)
	SaveAutomaticRolloutStageSnapshot(context.Context, ReleasePerformanceRolloutStage, api.ReleasePerformanceSnapshotSummary, []byte) error
	ListReleasePerformanceRolloutHistory(ctx context.Context, appID, targetID, after string, limit int32) ([]ReleasePerformanceRolloutHistoryEntry, error)
}

type ReleasePerformanceRolloutHistoryEntry struct {
	ID        string
	Stage     *api.ReleasePerformanceRolloutStageCapture
	Promotion *api.ReleasePerformancePromotionCapture
}

func (s *PgStore) ListDueReleasePerformanceRolloutStages(ctx context.Context, since, readyBefore time.Time, after ReleasePerformanceRolloutStage, limit int32) ([]ReleasePerformanceRolloutStage, error) {
	afterAt, afterID := since, uuid.Nil.String()
	if after.Stage.EndedAt != nil {
		afterAt, afterID = *after.Stage.EndedAt, after.Stage.ID
	}
	rows, err := sqlc.New().ListDueReleasePerformanceRolloutStages(ctx, s.pool, sqlc.ListDueReleasePerformanceRolloutStagesParams{
		Since: pgtype.Timestamptz{Time: since, Valid: true}, ReadyBefore: pgtype.Timestamptz{Time: readyBefore, Valid: true},
		AfterAt: pgtype.Timestamptz{Time: afterAt, Valid: true}, AfterID: afterID, BatchSize: limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list due rollout performance stages: %w", err)
	}
	stages := make([]ReleasePerformanceRolloutStage, 0, len(rows))
	for _, row := range rows {
		stages = append(stages, ReleasePerformanceRolloutStage{
			AppID: row.AppID, BaselineID: row.BaselineID, TargetID: row.TargetID,
			Stage: rolloutCaptureStage(row.ID, row.Step, row.TargetPercent, row.StartedAt, row.EndedAt),
		})
	}
	return stages, nil
}

func (s *PgStore) SaveAutomaticRolloutStageSnapshot(ctx context.Context, capture ReleasePerformanceRolloutStage, summary api.ReleasePerformanceSnapshotSummary, evidence []byte) error {
	if capture.Stage.EndedAt == nil {
		return fmt.Errorf("save rollout performance snapshot: stage %s is open", capture.Stage.ID)
	}
	_, err := sqlc.New().InsertAutomaticRolloutStageSnapshot(ctx, s.pool, sqlc.InsertAutomaticRolloutStageSnapshotParams{
		ID: summary.ID, AppID: capture.AppID, StageID: capture.Stage.ID,
		EndedAt:    pgtype.Timestamptz{Time: *capture.Stage.EndedAt, Valid: true},
		ObservedAt: pgtype.Timestamptz{Time: summary.ObservedAt, Valid: true}, Evidence: evidence, EvidenceStatus: summary.EvidenceStatus,
	})
	if err != nil {
		return fmt.Errorf("save rollout performance snapshot: %w", err)
	}
	return nil
}

func (s *PgStore) ListReleasePerformanceRolloutHistory(ctx context.Context, appID, targetID, after string, limit int32) ([]ReleasePerformanceRolloutHistoryEntry, error) {
	rows, err := sqlc.New().ListReleasePerformanceRolloutHistory(ctx, s.pool, sqlc.ListReleasePerformanceRolloutHistoryParams{
		AppID: appID, TargetID: targetID, AfterID: after, PageLimit: limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list release performance rollout history: %w", err)
	}
	if after != "" && len(rows) == 0 {
		valid, err := sqlc.New().HasReleasePerformanceRolloutCursor(ctx, s.pool, sqlc.HasReleasePerformanceRolloutCursorParams{
			AppID: appID, TargetID: targetID, AfterID: after,
		})
		if err != nil {
			return nil, fmt.Errorf("validate rollout history cursor: %w", err)
		}
		if !valid {
			return nil, ErrInvalidArgument
		}
	}
	entries := make([]ReleasePerformanceRolloutHistoryEntry, 0, len(rows))
	for _, row := range rows {
		if row.LastStageID != "" {
			entries = append(entries, ReleasePerformanceRolloutHistoryEntry{ID: row.ID, Promotion: &api.ReleasePerformancePromotionCapture{
				Promotion: api.ReleasePerformancePromotion{
					ID: row.ID, Scope: row.Scope, LastStageID: row.LastStageID,
					BaselineDeploymentID: row.BaselineID, TargetDeploymentID: targetID,
					PromotedAt: row.StartedAt.Time.UTC(), FullTrafficEndedAt: timestamptzToTimePtr(row.EndedAt),
					RolloutStartedAt: timestamptzToTimePtr(row.RolloutStartedAt), BaselineFullStartedAt: timestamptzToTimePtr(row.BaselineFullStartedAt),
				},
				SnapshotID: row.SnapshotID, EvidenceStatus: row.EvidenceStatus,
			}})
			continue
		}
		entries = append(entries, ReleasePerformanceRolloutHistoryEntry{ID: row.ID, Stage: &api.ReleasePerformanceRolloutStageCapture{
			Stage:                rolloutCaptureStage(row.ID, row.Step, row.TargetPercent, row.StartedAt, row.EndedAt),
			BaselineDeploymentID: row.BaselineID, SnapshotID: row.SnapshotID, EvidenceStatus: row.EvidenceStatus,
		}})
	}
	return entries, nil
}

func rolloutCaptureStage(id string, step, percent int32, startedAt, endedAt pgtype.Timestamptz) api.DebugCompareRolloutStage {
	stage := api.DebugCompareRolloutStage{
		ID: id, Step: int(step), TargetTrafficPercent: int(percent), StartedAt: startedAt.Time.UTC(),
	}
	if endedAt.Valid {
		end := endedAt.Time.UTC()
		stage.EndedAt = &end
	}
	return stage
}
