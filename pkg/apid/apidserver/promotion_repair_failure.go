package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) promotionRepairFailure(ctx context.Context, receipt api.DeploymentPromotionReceipt, appID, attempt string) (api.PromotionServingVerification, error) {
	if proof, err := receipt.PromotionFailure(appID, attempt); err == nil {
		return proof, nil
	}
	return s.savedPreviewRepairFailure(ctx, receipt, appID, attempt)
}

func (s *server) savedPreviewRepairFailure(ctx context.Context, receipt api.DeploymentPromotionReceipt, appID, attempt string) (api.PromotionServingVerification, error) {
	store, ok := s.store.(state.ComparisonRolloutHistoryStore)
	if !ok || !receipt.CanHaveSavedPreviewRepair(appID, attempt) {
		return api.PromotionServingVerification{}, state.ErrNotFound
	}
	rows, _, err := store.ListComparisonRolloutOutcomes(ctx, appID, api.ReleaseGitHubCheckAborted, attempt, cursor.Key{}, 1)
	if err != nil {
		return api.PromotionServingVerification{}, err
	}
	if len(rows) == 1 {
		if proof := receipt.MatchSavedPreviewRepairFailure(rows[0]); proof != nil {
			return *proof, nil
		}
	}
	return api.PromotionServingVerification{}, state.ErrNotFound
}
