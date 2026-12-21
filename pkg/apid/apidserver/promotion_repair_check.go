package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) promotionRepairCheck(ctx context.Context, app state.App, d state.Deployment, target api.ProductionRepairVerificationTarget) (state.PromotionRepairCheck, int, *api.Problem) {
	var out state.PromotionRepairCheck
	drafts, hasDrafts := s.store.(state.PromotionRepairDraftStore)
	receipts, hasReceipts := s.store.(state.DeploymentPromotionReceiptStore)
	reviews, hasReviews := s.store.(state.PreviewProductionReviewReader)
	if !hasDrafts || !hasReceipts || !hasReviews {
		return out, 0, api.ErrCapacity("registered repair verification is unavailable")
	}
	unavailable := func(err error) *api.Problem {
		if errors.Is(err, state.ErrNotFound) {
			return &api.ErrStalePullRequestPromotion().Problem
		}
		return api.ErrCapacity("could not read the registered repair evidence")
	}
	source, err := receipts.DeploymentPromotionReceipt(ctx, app.ID, target.FromPromotion)
	if err != nil {
		return out, 0, unavailable(err)
	}
	failure, err := s.promotionRepairFailure(ctx, source, app.ID, target.FromPromotion)
	if err != nil {
		return out, 0, unavailable(err)
	}
	path := failure.ProductionVerificationPath()
	draft, err := drafts.PromotionRepairDraft(ctx, source)
	if err != nil {
		return out, 0, unavailable(err)
	}
	if path == "" || !api.ValidAgentRepository(draft.Repository) ||
		draft.PRNumber != target.PRNumber || draft.FixCommit != target.FixCommitSHA {
		return out, 0, unavailable(state.ErrNotFound)
	}
	record, err := reviews.PreviewProductionReviewForPullRequest(ctx, app, draft.PRNumber, draft.Repository)
	if err != nil {
		return out, 0, unavailable(err)
	}
	if record.CandidateID != d.ID || record.Handoff.MergeCommitSHA != d.CommitSHA ||
		record.Handoff.PreviewCommitSHA != draft.FixCommit || !strings.EqualFold(record.Handoff.Repository, draft.Repository) ||
		record.Handoff.PreviewDeploymentID != target.PreviewDeploymentID || record.VerifiedPath != path ||
		record.Handoff.PreviewVerifiedAt == nil || record.Handoff.PreviewVerifiedAt.IsZero() ||
		d.Kind != state.DeploymentKindGitHub || d.Status != state.DeployLive || d.TrafficPercent != 0 {
		return out, 0, unavailable(state.ErrNotFound)
	}
	staged := apihostingreceipt.StagedDeploymentResponse(api.DeploymentResponse{ID: d.ID, AppID: d.AppID,
		CommitSHA: d.CommitSHA, SourceURL: d.SourceURL, Status: string(d.Status), StageState: d.StageState, APIHostingReceipt: d.APIHostingReceipt})
	out = state.PromotionRepairCheck{SourceHash: source.RequestHash, Repository: draft.Repository, Path: path}
	if staged != nil && staged.Path == path && staged.Status == "verified" && staged.HTTPStatus >= 200 && staged.HTTPStatus < 300 {
		return out, staged.HTTPStatus, nil
	}
	probe := responsecheck.Service{Store: s.store, GatewayURL: s.gatewayControlURL(ctx)}
	input := api.DeploymentResponseCheckRequest{AppID: app.ID, ProjectID: app.ProjectID, Scope: api.DefaultEnvScope, Path: path}
	result, problem := probe.Probe(ctx, app.Slug, d.ID, input)
	if problem != nil {
		return out, 0, problem
	}
	if !result.Matches(input, d.ID) || result.HTTPStatus < 200 || result.HTTPStatus >= 300 {
		return out, 0, api.NewProblem(http.StatusConflict, "staged_response_not_verified", "The repair candidate did not pass staging", "The original GET must return a successful response from the exact staged release.")
	}
	return out, result.HTTPStatus, nil
}
