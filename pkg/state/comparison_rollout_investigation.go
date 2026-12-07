package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ComparisonRolloutInvestigationClaim struct {
	AppID, AttemptID string
	SavedPreview     bool
	EnqueuedAt       time.Time
	LeaseUntil       time.Time
}

type ComparisonRolloutInvestigationStore interface {
	ComparisonRolloutHistoryStore
	DeploymentPromotionReceiptStore
	ClaimComparisonRolloutInvestigations(context.Context, int) ([]ComparisonRolloutInvestigationClaim, error)
	CompleteComparisonRolloutInvestigation(context.Context, ComparisonRolloutInvestigationClaim, api.RolloutInvestigationEvidence) (bool, error)
}

func (s *PgStore) ClaimComparisonRolloutInvestigations(ctx context.Context, limit int) ([]ComparisonRolloutInvestigationClaim, error) {
	rows, err := sqlc.New().ClaimComparisonRolloutInvestigations(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, err
	}
	claims := make([]ComparisonRolloutInvestigationClaim, 0, len(rows))
	for _, row := range rows {
		claims = append(claims, ComparisonRolloutInvestigationClaim{
			AppID: row.AppID, AttemptID: row.AttemptID, EnqueuedAt: row.EnqueuedAt.Time, LeaseUntil: row.CollectAfter.Time,
			SavedPreview: row.SavedPreview,
		})
	}
	return claims, nil
}

func (s *PgStore) CompleteComparisonRolloutInvestigation(ctx context.Context, claim ComparisonRolloutInvestigationClaim, evidence api.RolloutInvestigationEvidence) (bool, error) {
	raw, err := json.Marshal(evidence)
	if err != nil {
		return false, err
	}
	q := sqlc.New()
	params := sqlc.CompleteComparisonRolloutInvestigationParams{
		AppID: mustPgUUID(claim.AppID), AttemptID: claim.AttemptID, Evidence: raw,
		LeaseUntil: pgtype.Timestamptz{Time: claim.LeaseUntil, Valid: true}, SavedPreview: claim.SavedPreview,
	}
	if !claim.SavedPreview {
		return q.CompleteComparisonRolloutInvestigation(ctx, s.pool, params)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The signed delivery trigger locks the app. Keep the same lock order as
	// traffic transitions and app deletion before changing the investigation.
	if _, err := q.LockComparisonRolloutNotificationApp(ctx, tx, params.AppID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	completed, err := q.CompleteComparisonRolloutInvestigation(ctx, tx, params)
	if err != nil || !completed {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

func projectComparisonRolloutInvestigation(row sqlc.ListComparisonRolloutOutcomesRow) (*api.ProductionRolloutInvestigation, error) {
	if row.InvestigationID == "" {
		return nil, nil
	}
	result := &api.ProductionRolloutInvestigation{
		ID: row.InvestigationID, EnqueuedAt: row.EnqueuedAt.Time.UTC(), Status: "pending",
	}
	if row.CompletedAt.Valid {
		if err := json.Unmarshal(row.InvestigationEvidence, &result.RolloutInvestigationEvidence); err != nil {
			return nil, err
		}
		completed := row.CompletedAt.Time.UTC()
		result.CompletedAt = &completed
		result.Status = "partial"
		if result.LastPassing != nil && result.Telemetry != nil && result.Telemetry.Status == "available" {
			result.Status = "complete"
		}
	}
	return result, nil
}
