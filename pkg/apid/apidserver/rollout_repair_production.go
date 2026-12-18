package apidserver

import (
	"context"
	"errors"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) rolloutRepairProduction(ctx context.Context, app state.App, repair previewrepro.ProductionRepair,
	target previewrepro.ProductionFixTarget,
) (previewrepro.ProductionFixRelease, error) {
	return previewrepro.ResolveProductionFixRelease(repair, target, func(string) (*api.PreviewProductionHandoff, error) {
		reviews, ok := s.store.(state.PreviewProductionReviewReader)
		if !ok {
			return nil, nil
		}
		review, err := reviews.PreviewProductionReviewForPullRequest(ctx, app, target.PRNumber, repair.Repository)
		if errors.Is(err, state.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		handoff, err := s.retainedPreviewProduction(ctx, app, review)
		handoff.PreviewVerificationPathMatches = review.VerifiedPath == repair.Path
		return &handoff, err
	})
}

func rolloutRepairPromotionPath(app, attempt string) string {
	return "/dashboard/apps/" + url.PathEscape(app) + "/rollouts/" + url.PathEscape(attempt) + "/repair-promotion"
}

func rolloutRepairProductionStatus(fix previewrepro.ProductionFixRelease) string {
	if rolloutRepairNeedsApproval(fix) {
		return "The staged repair is waiting for release approval."
	}
	switch fix.Status {
	case "waiting_for_candidate", "waiting_for_staged_candidate":
		return "The repair merged. Waiting for its exact staged production deployment."
	case "preview_verification_required":
		return "The merged repair needs a retained verification of the original GET on its exact private preview."
	case "commit_changed":
		return "The merged pull request head differs from the reviewed repair."
	case "awaiting_staged_check":
		return "The repair is staged at zero traffic. Check the original GET before approving promotion."
	case "awaiting_promotion":
		return "The staged repair is ready for production review and approval."
	case "verification_pending", "awaiting_verification":
		return "The repair was promoted. Gregale is checking the original GET on production."
	case "verified":
		return "Production repair verified."
	case "failed":
		return "The promoted repair failed the original production GET."
	case "superseded":
		return "Production traffic changed before the repair could be verified."
	case "verification_unavailable":
		return "The production repair verification is unavailable."
	case "candidate_unavailable":
		return "The exact staged repair deployment is unavailable."
	default:
		return "Waiting for the verified repair pull request to merge."
	}
}

func rolloutRepairNeedsApproval(fix previewrepro.ProductionFixRelease) bool {
	candidate := fix.Handoff.Candidate
	return candidate != nil && candidate.Evidence != nil && candidate.Evidence.NextAction != nil &&
		candidate.Evidence.NextAction.Kind == api.ReleaseActionReviewApproval
}
