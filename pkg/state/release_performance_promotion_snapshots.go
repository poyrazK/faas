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

type ReleasePerformancePromotion struct {
	AppID     string
	Promotion api.ReleasePerformancePromotion
}

type PromotionReleasePerformanceSnapshotStore interface {
	ListDueReleasePerformancePromotions(ctx context.Context, since, readyBefore time.Time, after ReleasePerformancePromotion, limit int32) ([]ReleasePerformancePromotion, error)
	SaveAutomaticPromotionSnapshot(context.Context, ReleasePerformancePromotion, time.Time, api.ReleasePerformanceSnapshotSummary, []byte) error
	SeedReleaseFullTraffic(ctx context.Context, afterID string, limit int32) (string, error)
}

func (s *PgStore) ListDueReleasePerformancePromotions(ctx context.Context, since, readyBefore time.Time, after ReleasePerformancePromotion, limit int32) ([]ReleasePerformancePromotion, error) {
	afterAt, afterID := since, uuid.Nil.String()
	if after.Promotion.ID != "" {
		afterAt, afterID = after.Promotion.PromotedAt, after.Promotion.ID
	}
	rows, err := sqlc.New().ListDueReleasePerformancePromotions(ctx, s.pool, sqlc.ListDueReleasePerformancePromotionsParams{
		Since: pgtype.Timestamptz{Time: since, Valid: true}, ReadyBefore: pgtype.Timestamptz{Time: readyBefore, Valid: true},
		AfterAt: pgtype.Timestamptz{Time: afterAt, Valid: true}, AfterID: afterID, BatchSize: limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list due release promotions: %w", err)
	}
	out := make([]ReleasePerformancePromotion, 0, len(rows))
	for _, row := range rows {
		out = append(out, ReleasePerformancePromotion{AppID: row.AppID, Promotion: api.ReleasePerformancePromotion{
			ID: row.ID, Scope: row.Scope, LastStageID: row.LastStageID,
			BaselineDeploymentID: row.BaselineID, TargetDeploymentID: row.TargetID,
			PromotedAt: row.StartedAt.Time.UTC(), FullTrafficEndedAt: timestamptzToTimePtr(row.EndedAt),
			RolloutStartedAt: timestamptzToTimePtr(row.RolloutStartedAt), BaselineFullStartedAt: timestamptzToTimePtr(row.BaselineFullStartedAt),
		}})
	}
	return out, nil
}

func (s *PgStore) SaveAutomaticPromotionSnapshot(ctx context.Context, capture ReleasePerformancePromotion, targetUntil time.Time, summary api.ReleasePerformanceSnapshotSummary, evidence []byte) error {
	_, err := sqlc.New().InsertAutomaticPromotionSnapshot(ctx, s.pool, sqlc.InsertAutomaticPromotionSnapshotParams{
		ID: summary.ID, AppID: capture.AppID, PromotionID: capture.Promotion.ID,
		TargetUntil: pgtype.Timestamptz{Time: targetUntil, Valid: true}, ObservedAt: pgtype.Timestamptz{Time: summary.ObservedAt, Valid: true},
		Evidence: evidence, EvidenceStatus: summary.EvidenceStatus,
	})
	if err != nil {
		return fmt.Errorf("save automatic promotion snapshot: %w", err)
	}
	return nil
}

// SeedReleaseFullTraffic starts observation at the current committed weights
// for lanes that had already settled before full traffic recording was enabled.
func (s *PgStore) SeedReleaseFullTraffic(ctx context.Context, afterID string, limit int32) (string, error) {
	if afterID == "" {
		afterID = uuid.Nil.String()
	}
	q := sqlc.New()
	rows, err := q.ListReleaseFullTrafficSeeds(ctx, s.pool, sqlc.ListReleaseFullTrafficSeedsParams{AfterID: afterID, BatchSize: limit})
	if err != nil {
		return afterID, err
	}
	for _, row := range rows {
		if err := q.ObserveReleaseFullTrafficSeed(ctx, s.pool, sqlc.ObserveReleaseFullTrafficSeedParams{AppID: row.AppID, Scope: row.Scope}); err != nil {
			return afterID, fmt.Errorf("observe full traffic for %s: %w", row.AppID, err)
		}
		afterID = row.ID
	}
	if len(rows) < int(limit) {
		return "", nil
	}
	return afterID, nil
}
