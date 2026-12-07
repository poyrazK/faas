package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ReleasePerformanceSnapshotStore interface {
	SaveReleasePerformanceSnapshot(context.Context, string, api.ReleasePerformanceSnapshotSummary, []byte) (api.ReleasePerformanceSnapshot, bool, error)
	ReadReleasePerformanceSnapshot(context.Context, string, string) (api.ReleasePerformanceSnapshot, error)
	ListReleasePerformanceSnapshots(context.Context, string, string, string, int32) ([]api.ReleasePerformanceSnapshotSummary, error)
}

type ReleasePerformanceHandoff struct {
	AppID, BaselineID, TargetID string
	RecordedAt                  time.Time
}

type ReleasePerformanceHandoffCoverage struct {
	BaselineCovered, TargetCovered bool
}

type AutomaticReleasePerformanceSnapshotStore interface {
	ListDueReleasePerformanceHandoffs(ctx context.Context, since, readyBefore time.Time, after ReleasePerformanceHandoff, limit int32) ([]ReleasePerformanceHandoff, error)
	SaveAutomaticReleasePerformanceSnapshot(context.Context, ReleasePerformanceHandoff, api.ReleasePerformanceSnapshotSummary, []byte) error
	ReadAutomaticReleasePerformanceSnapshot(ctx context.Context, appID, targetID string) (api.ReleasePerformanceCaptureStatus, error)
	ReadDirectReleaseHandoffCoverage(ctx context.Context, appID, targetID string) (ReleasePerformanceHandoffCoverage, error)
}

func (s *PgStore) ReadDirectReleaseHandoffCoverage(ctx context.Context, appID, targetID string) (ReleasePerformanceHandoffCoverage, error) {
	row, err := sqlc.New().ReadDirectReleaseHandoffCoverage(ctx, s.pool, sqlc.ReadDirectReleaseHandoffCoverageParams{AppID: appID, TargetID: targetID})
	return ReleasePerformanceHandoffCoverage(row), routePolicyReadError(err)
}

func (s *PgStore) ListDueReleasePerformanceHandoffs(ctx context.Context, since, readyBefore time.Time, after ReleasePerformanceHandoff, limit int32) ([]ReleasePerformanceHandoff, error) {
	if after.TargetID == "" {
		after = ReleasePerformanceHandoff{RecordedAt: since, TargetID: uuid.Nil.String()}
	}
	rows, err := sqlc.New().ListDueReleasePerformanceHandoffs(ctx, s.pool, sqlc.ListDueReleasePerformanceHandoffsParams{
		Since: pgtype.Timestamptz{Time: since, Valid: true}, ReadyBefore: pgtype.Timestamptz{Time: readyBefore, Valid: true},
		AfterAt: pgtype.Timestamptz{Time: after.RecordedAt, Valid: true}, AfterID: after.TargetID, BatchSize: limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list performance handoffs: %w", err)
	}
	handoffs := make([]ReleasePerformanceHandoff, 0, len(rows))
	for _, row := range rows {
		handoffs = append(handoffs, ReleasePerformanceHandoff{
			AppID: row.AppID, BaselineID: row.BaselineID, TargetID: row.TargetID, RecordedAt: row.RecordedAt.Time.UTC(),
		})
	}
	return handoffs, nil
}

func (s *PgStore) SaveAutomaticReleasePerformanceSnapshot(ctx context.Context, handoff ReleasePerformanceHandoff, summary api.ReleasePerformanceSnapshotSummary, evidence []byte) error {
	_, err := sqlc.New().InsertAutomaticReleasePerformanceSnapshot(ctx, s.pool, sqlc.InsertAutomaticReleasePerformanceSnapshotParams{
		ID: summary.ID, AppID: handoff.AppID, BaselineID: handoff.BaselineID, TargetID: handoff.TargetID,
		HandoffAt:  pgtype.Timestamptz{Time: handoff.RecordedAt, Valid: true},
		ObservedAt: pgtype.Timestamptz{Time: summary.ObservedAt, Valid: true}, Evidence: evidence, EvidenceStatus: summary.EvidenceStatus,
	})
	if err != nil {
		return fmt.Errorf("save automatic performance snapshot: %w", err)
	}
	return nil
}

func (s *PgStore) ReadAutomaticReleasePerformanceSnapshot(ctx context.Context, appID, targetID string) (api.ReleasePerformanceCaptureStatus, error) {
	row, err := sqlc.New().ReadAutomaticReleasePerformanceSnapshot(ctx, s.pool, sqlc.ReadAutomaticReleasePerformanceSnapshotParams{AppID: appID, TargetID: targetID})
	if err != nil {
		return api.ReleasePerformanceCaptureStatus{}, routePolicyReadError(err)
	}
	handoff, err := time.Parse(time.RFC3339Nano, row.HandoffAt)
	if err != nil {
		return api.ReleasePerformanceCaptureStatus{}, fmt.Errorf("decode automatic performance handoff: %w", err)
	}
	return api.ReleasePerformanceCaptureStatus{
		Status: api.ReleasePerformanceCaptureSaved, HandoffAt: &handoff, SnapshotID: row.ID, EvidenceStatus: row.EvidenceStatus,
	}, nil
}

func (s *PgStore) SaveReleasePerformanceSnapshot(ctx context.Context, appID string, summary api.ReleasePerformanceSnapshotSummary, evidence []byte) (api.ReleasePerformanceSnapshot, bool, error) {
	q := sqlc.New()
	inserted, err := q.InsertReleasePerformanceSnapshot(ctx, s.pool, sqlc.InsertReleasePerformanceSnapshotParams{
		ID: summary.ID, AppID: appID, BaselineID: summary.BaselineDeploymentID,
		TargetID:   summary.TargetDeploymentID,
		ObservedAt: pgtype.Timestamptz{Time: summary.ObservedAt, Valid: true},
		Evidence:   evidence, EvidenceStatus: summary.EvidenceStatus,
	})
	if err != nil {
		return api.ReleasePerformanceSnapshot{}, false, fmt.Errorf("save performance snapshot: %w", err)
	}
	// Read after the insert so a concurrent identical save is visible even
	// when ON CONFLICT prevented this request from inserting its own row.
	row, err := s.ReadReleasePerformanceSnapshot(ctx, appID, summary.ID)
	return row, inserted > 0, err
}

func (s *PgStore) ReadReleasePerformanceSnapshot(ctx context.Context, appID, id string) (api.ReleasePerformanceSnapshot, error) {
	row, err := sqlc.New().ReadReleasePerformanceSnapshot(ctx, s.pool, sqlc.ReadReleasePerformanceSnapshotParams{AppID: appID, ID: id})
	if err != nil {
		return api.ReleasePerformanceSnapshot{}, routePolicyReadError(err)
	}
	out := api.ReleasePerformanceSnapshot{ReleasePerformanceSnapshotSummary: api.ReleasePerformanceSnapshotSummary{
		ID: row.ID, BaselineDeploymentID: row.BaselineDeploymentID, TargetDeploymentID: row.TargetDeploymentID,
		ObservedAt: row.ObservedAt.Time.UTC(), SavedAt: row.SavedAt.Time.UTC(),
		CaptureSource: row.CaptureSource, EvidenceStatus: row.EvidenceStatus,
		RolloutStageID: row.RolloutStageID, PromotionID: row.PromotionID,
	}}
	if err := json.Unmarshal(row.Evidence, &out.ReleasePerformanceSnapshotEvidence); err != nil {
		return out, fmt.Errorf("decode performance snapshot: %w", err)
	}
	return out, nil
}

func (s *PgStore) ListReleasePerformanceSnapshots(ctx context.Context, appID, targetID, before string, limit int32) ([]api.ReleasePerformanceSnapshotSummary, error) {
	rows, err := sqlc.New().ListReleasePerformanceSnapshots(ctx, s.pool, sqlc.ListReleasePerformanceSnapshotsParams{
		AppID: appID, TargetID: targetID, BeforeID: before, PageLimit: limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list performance snapshots: %w", err)
	}
	if before != "" && len(rows) == 0 {
		valid, err := sqlc.New().HasReleasePerformanceSnapshotCursor(ctx, s.pool, sqlc.HasReleasePerformanceSnapshotCursorParams{
			AppID: appID, TargetID: targetID, BeforeID: before,
		})
		if err != nil {
			return nil, fmt.Errorf("validate performance snapshot cursor: %w", err)
		}
		if !valid {
			return nil, ErrInvalidArgument
		}
	}
	out := make([]api.ReleasePerformanceSnapshotSummary, 0, len(rows))
	for _, row := range rows {
		out = append(out, api.ReleasePerformanceSnapshotSummary{
			ID: row.ID, BaselineDeploymentID: row.BaselineDeploymentID, TargetDeploymentID: row.TargetDeploymentID,
			ObservedAt: row.ObservedAt.Time.UTC(), SavedAt: row.SavedAt.Time.UTC(),
			CaptureSource: row.CaptureSource, EvidenceStatus: row.EvidenceStatus,
			RolloutStageID: row.RolloutStageID, PromotionID: row.PromotionID,
		})
	}
	return out, nil
}
