package apidserver

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) runPromotionRepairPreviewWorker(ctx context.Context) {
	store, ok := s.store.(state.PromotionRepairPreviewStore)
	if !ok {
		return
	}
	ticker := time.NewTicker(promotionCheckPoll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		s.runPromotionRepairPreviewPass(ctx, store)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) runPromotionRepairPreviewPass(ctx context.Context, store state.PromotionRepairPreviewStore) {
	claims, err := store.ClaimPromotionRepairPreviews(ctx, 4)
	if err != nil {
		logCustomerFailure(s.log, "claim repair preview checks", err)
		return
	}
	for _, claim := range claims {
		if ctx.Err() != nil {
			return
		}
		checkCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		err := s.checkPromotionRepairPreview(checkCtx, store, claim)
		cancel()
		if err != nil && !errors.Is(err, state.ErrConflict) {
			logCustomerFailure(s.log, "verify repair preview", err)
		}
	}
}

func (s *server) checkPromotionRepairPreview(ctx context.Context, store state.PromotionRepairPreviewStore, claim state.PromotionRepairPreviewClaim) error {
	plan := claim.Plan
	if plan.App != claim.App || plan.PromotionAttemptID != claim.AttemptID || !api.ValidPreviewReviewPath(plan.Path) ||
		!api.ValidSourceConfigurationCommit(plan.FixCommit) {
		return state.ErrConflict
	}
	preview, err := s.store.AppByID(ctx, claim.PreviewID)
	if err != nil {
		return err
	}
	if preview.Slug != claim.Preview || preview.AccountID != claim.AccountID || preview.PreviewOfSlug != claim.App ||
		preview.PreviewPrNumber != plan.PRNumber || preview.PreviewPrState != state.PreviewPrStateOpen || !preview.RequireAuthn {
		return state.ErrConflict
	}
	reader, ok := s.store.(state.PRPreviewEnvironmentReader)
	if !ok {
		return state.ErrConflict
	}
	env, deployment, problem := selectPreviewVerification(ctx, reader, preview, plan.FixCommit)
	if problem != nil || deployment != claim.DeploymentID || len(env.Members) != 1 || env.Set.BranchFallback != "" ||
		env.Set.InstallationID != plan.InstallationID || env.Set.RepoFullName != plan.Repository {
		return state.ErrConflict
	}
	binding := ci.GitHubBinding{AccountID: claim.AccountID, Repository: plan.Repository,
		GitHubBindingRequest: ci.GitHubBindingRequest{InstallationID: plan.InstallationID}}
	if err := s.matchPromotionRepairPullRequest(ctx, binding, plan); err != nil {
		return err
	}
	probe := responsecheck.Service{Store: s.store, GatewayURL: s.gatewayControlURL(ctx)}
	result, problem := probe.Probe(ctx, preview.Slug, deployment, api.DeploymentResponseCheckRequest{
		AppID: preview.ID, ProjectID: preview.ProjectID, Scope: api.DefaultEnvScope, Path: plan.Path,
	})
	if problem != nil {
		return problem
	}
	if err := s.matchPromotionRepairPullRequest(ctx, binding, plan); err != nil {
		return err
	}
	proof := api.PreviewVerificationResponse{RootSlug: preview.Slug, CommitSHA: plan.FixCommit, DeploymentID: deployment,
		HTTPStatus: result.HTTPStatus, Verified: result.HTTPStatus < 300, CheckedAt: time.Now().UTC(), CheckedPath: plan.Path}
	if proof.Verified {
		proof.ReviewURL = api.PreviewDeploymentReviewURL(dashboardAPIHost(s.platformHost()), preview.Slug, deployment)
	}
	return store.CompletePromotionRepairPreview(ctx, claim, env.Set, proof)
}

func (s *server) matchPromotionRepairPullRequest(ctx context.Context, binding ci.GitHubBinding, plan state.PromotionRepairSubmissionPlan) error {
	pr, err := s.resolveCIAutomationPullRequest(ctx, binding, plan.PRNumber)
	if err != nil {
		return err
	}
	if !pr.Valid(int64(plan.PRNumber)) || pr.State != "open" || pr.HeadSHA != plan.FixCommit || pr.BaseBranch != plan.BaseBranch ||
		pr.HeadRepositoryID != plan.RepositoryID || pr.BaseRepositoryID != plan.RepositoryID ||
		!strings.EqualFold(pr.HeadRepository, plan.Repository) || !strings.EqualFold(pr.BaseRepository, plan.Repository) {
		return state.ErrConflict
	}
	return nil
}
