package state

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProductionReplayReleaseStore interface {
	FindComparisonRepairMerge(context.Context, App, string, string, string) (PreviewProductionReview, error)
	LatestComparisonRepairPromotion(context.Context, string, string, string) (api.DeploymentPromotionReceipt, error)
}

func (s *PgStore) FindComparisonRepairMerge(ctx context.Context, app App, comparison, repo, fix string) (PreviewProductionReview, error) {
	ids, err := sqlc.New().FindComparisonRepairMerge(ctx, s.pool, sqlc.FindComparisonRepairMergeParams{
		AppID: mustPgUUID(app.ID), Repository: repo, FixCommit: fix, ComparisonID: comparison,
	})
	if err != nil {
		return PreviewProductionReview{}, mapErr(err)
	}
	if len(ids) == 0 {
		return PreviewProductionReview{}, ErrNotFound
	}
	if len(ids) != 1 {
		return PreviewProductionReview{}, ErrReleaseReviewChanged
	}
	return s.PreviewProductionReviewByID(ctx, app, pgUUIDString(ids[0]))
}

func (s *PgStore) LatestComparisonRepairPromotion(ctx context.Context, app, deployment, comparison string) (api.DeploymentPromotionReceipt, error) {
	attempt, err := sqlc.New().LatestComparisonRepairPromotionAttempt(ctx, s.pool, sqlc.LatestComparisonRepairPromotionAttemptParams{
		AppID: mustPgUUID(app), DeploymentID: mustPgUUID(deployment), ComparisonID: comparison,
	})
	if err != nil {
		return api.DeploymentPromotionReceipt{}, mapErr(err)
	}
	return readPromotionReceipt(ctx, s.pool, app, attempt)
}

type comparisonRepairCheckKey struct{}

type ComparisonRepairCheck struct {
	ReviewID string
	Target   api.ProductionRepairVerificationTarget
	Path     string
}

func ContextWithComparisonRepairCheck(ctx context.Context, check ComparisonRepairCheck) context.Context {
	return context.WithValue(ctx, comparisonRepairCheckKey{}, check)
}

func enqueueComparisonRepairVerification(ctx context.Context, tx sqlc.DBTX, receipt api.DeploymentPromotionReceipt, target api.ProductionRepairVerificationTarget) error {
	check, ok := ctx.Value(comparisonRepairCheckKey{}).(ComparisonRepairCheck)
	if !ok || check.Target != target || !target.Valid() || !api.ValidPreviewReviewPath(check.Path) ||
		!api.ValidDeploymentResponseCheckID(check.ReviewID) || receipt.Scope != api.DefaultEnvScope {
		return ErrReleaseReviewChanged
	}
	_, err := sqlc.New().LockComparisonRepairPromotionReview(ctx, tx, sqlc.LockComparisonRepairPromotionReviewParams{
		ReviewID: mustPgUUID(check.ReviewID), AppID: mustPgUUID(receipt.AppID), ComparisonID: mustPgUUID(target.FromComparison),
		DeploymentID: mustPgUUID(receipt.DeploymentID), PreviewDeploymentID: mustPgUUID(target.PreviewDeploymentID),
		PrNumber: int32(target.PRNumber), FixCommit: target.FixCommitSHA,
	})
	if errors.Is(mapErr(err), ErrNotFound) {
		return ErrReleaseReviewChanged
	}
	if err != nil {
		return err
	}
	if target.Rollout == api.ReleaseAutomationBalanced {
		return enqueueComparisonCanary(ctx, tx, receipt, target, check.Path)
	}
	return enqueueProductionRepairCheck(ctx, tx, receipt, target, check.Path)
}
