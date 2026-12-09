package state

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ComparisonRolloutOutcomeStore interface {
	LatestComparisonRolloutOutcome(context.Context, string) (api.ProductionRolloutOutcome, error)
}

type ComparisonRolloutHistoryStore interface {
	ListComparisonRolloutOutcomes(context.Context, string, string, string, cursor.Key, int) ([]api.ProductionRolloutHistoryEntry, cursor.Key, error)
}

func (s *PgStore) LatestComparisonRolloutOutcome(ctx context.Context, appID string) (api.ProductionRolloutOutcome, error) {
	items, _, err := s.ListComparisonRolloutOutcomes(ctx, appID, "", "", cursor.Key{}, 1)
	if err != nil {
		return api.ProductionRolloutOutcome{}, err
	}
	if len(items) == 0 {
		return api.ProductionRolloutOutcome{}, ErrNotFound
	}
	return items[0].ProductionRolloutOutcome, nil
}

func (s *PgStore) ListComparisonRolloutOutcomes(ctx context.Context, appID, status, attempt string, before cursor.Key, limit int) ([]api.ProductionRolloutHistoryEntry, cursor.Key, error) {
	rows, err := sqlc.New().ListComparisonRolloutOutcomes(ctx, s.pool, sqlc.ListComparisonRolloutOutcomesParams{
		AppID: mustPgUUID(appID), Status: status, AttemptID: attempt,
		BeforeAt: pgtype.Timestamptz{Time: before.CreatedAt, Valid: !before.IsZero()}, BeforeAttempt: before.ID,
		PageLimit: int32(limit + 1),
	})
	if err != nil {
		return nil, cursor.Key{}, err
	}
	var next cursor.Key
	if len(rows) > limit {
		last := rows[limit-1]
		next = cursor.Key{CreatedAt: last.FinishedAt.Time.UTC(), ID: last.AttemptID}
		rows = rows[:limit]
	}
	items := make([]api.ProductionRolloutHistoryEntry, 0, len(rows))
	for _, row := range rows {
		outcome, err := projectRetainedComparisonRollout(row)
		if err != nil {
			return nil, cursor.Key{}, err
		}
		if outcome != nil {
			investigation, err := projectComparisonRolloutInvestigation(row)
			if err != nil {
				return nil, cursor.Key{}, err
			}
			items = append(items, api.ProductionRolloutHistoryEntry{ProductionRolloutOutcome: *outcome, Investigation: investigation})
		}
	}
	return items, next, nil
}

func projectRetainedComparisonRollout(row sqlc.ListComparisonRolloutOutcomesRow) (*api.ProductionRolloutOutcome, error) {
	var check IncidentRepairCheck
	if err := json.Unmarshal(row.IncidentRepairCheck, &check); err != nil {
		return nil, err
	}
	var evidence api.PromotionServingVerifications
	if err := json.Unmarshal(row.ServingVerification, &evidence); err != nil {
		return nil, err
	}
	comparisonID := check.BalancedComparisonID()
	savedPreview := check.StagedPreviewCheckID != ""
	if !api.ValidProductionReplayComparisonID(comparisonID) || (savedPreview && evidence.StagedPreviewCheckID != comparisonID) ||
		!api.ValidPreviewReviewPath(check.Path) ||
		!api.ValidDeploymentResponseCheckID(row.ExpectedServingDeploymentID) || sameDeploymentID(row.DeploymentID, row.ExpectedServingDeploymentID) ||
		evidence.ComparisonCanary == nil {
		return nil, nil
	}
	out := &api.ProductionRolloutOutcome{
		DeploymentID: row.DeploymentID, PredecessorDeploymentID: row.ExpectedServingDeploymentID,
		PromotionAttemptID: row.AttemptID, ComparisonID: comparisonID, SavedPreview: savedPreview,
		Path: check.Path, ReleasePath: api.ReleaseDashboardPath(row.DeploymentID), FinishedAt: row.FinishedAt.Time.UTC(),
	}
	if savedPreview {
		out.PreviewComparisonURL = evidence.StagedPreviewComparisonURL
	}
	if row.RolloutState == "aborted" {
		out.Status = api.ReleaseGitHubCheckAborted
		if check := evidence.ComparisonCanary; check.Status == api.PromotionServingFailed {
			candidate := exactComparisonResponse(check.Candidate, out.DeploymentID, out.Path, row.AcceptedAt.Time)
			predecessor := exactComparisonResponse(check.Predecessor, out.PredecessorDeploymentID, out.Path, row.AcceptedAt.Time)
			if candidate != nil && candidate.Status == api.PromotionServingFailed && candidate.HTTPStatus >= 500 && !candidate.CheckedAt.After(out.FinishedAt) &&
				predecessor != nil && predecessor.Status == api.PromotionServingVerified && !predecessor.CheckedAt.After(out.FinishedAt) {
				out.CandidateFailure = candidate
			}
		}
		out.Verification = exactComparisonResponse(evidence.ComparisonCanary.Restoration, out.PredecessorDeploymentID, out.Path, out.FinishedAt)
		return out, nil
	}
	if savedPreview {
		out.Verification = exactComparisonResponse(evidence.Production, out.DeploymentID, out.Path, out.FinishedAt)
	} else {
		proof := evidence.Repairs[out.ComparisonID]
		out.Verification = exactComparisonResponse(&proof, out.DeploymentID, out.Path, out.FinishedAt)
	}
	if out.Verification == nil {
		return nil, nil
	}
	out.Status = out.Verification.Status
	return out, nil
}
