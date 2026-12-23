package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) enableFirstGitPreviewAutomation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var input api.FirstGitPreviewOperation
	p, ok := s.readFirstGitPreviewOperation(w, r, acct, &input)
	if !ok {
		return
	}
	if input.FreshProbe || input.StageProduction || input.ActivateProduction || input.ActivationReview != "" {
		api.WriteProblem(w, api.ErrValidation("stage_production is only available on preview apply, status, and verify"))
		return
	}
	out, problem := s.enrollFirstGitPreview(r, acct, p, input.RepositoryScope)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeFirstGitReceipt(w, out)
}

func (s *server) enrollFirstGitPreview(r *http.Request, acct state.Account, p firstGitPreviewPlan, repository bool) (api.FirstGitPreview, *api.Problem) {
	receipt := p.Receipt
	if p.PR == 0 && !repository {
		return receipt, api.ErrValidation("a repository preview can only enable repository-wide PR previews")
	}
	store, ok := s.store.(state.FirstGitPreviewAutomationStore)
	if !ok {
		return receipt, api.ErrCapacity("automatic PR previews are unavailable")
	}
	if !api.ValidPreviewReviewPath(receipt.CheckPath) {
		return receipt, api.ErrValidation("review a preview with an app-relative GET path without a query before enabling automatic previews")
	}
	app, dep, problem := s.acceptedFirstGitPreview(r, acct, p)
	if problem != nil {
		return receipt, problem
	}
	if dep.ID == "" {
		return receipt, firstGitPreviewVerificationRequired()
	}
	receipt.DeploymentID, receipt.DeploymentState = dep.ID, string(dep.Status)
	receipt.PreviewURL = appURLForDomain(app.Slug, s.domain)
	receipt.ReviewURL = api.PreviewDeploymentReviewURL(dashboardAPIHost(s.platformHost()), app.Slug, dep.ID)
	target := state.FirstGitPreviewEnrollment{AccountID: acct.ID, ParentID: p.parentID().String(),
		PreviewID: app.ID, RepoID: p.RepoID, CheckPath: receipt.CheckPath}
	ctx := githubscope.WithAccount(r.Context(), acct.ID)
	receipt.BaseBranch, receipt.PreviewAppLimit = p.Base, api.MustLimitsFor(acct.Plan).PreviewApps
	enabled, err := firstGitPreviewAlreadyEnabled(ctx, store, p, target, repository)
	if err != nil {
		return receipt, api.ErrCapacity("could not read the preview enrollment")
	}
	if enabled {
		var stages state.StageState
		if json.Unmarshal(dep.StageState, &stages) != nil || stages.PreviewVerification == nil ||
			!stages.PreviewVerification.Verified || !stages.PreviewVerification.Matches(app.Slug, receipt.CommitSHA, dep.ID) {
			return receipt, firstGitPreviewVerificationRequired()
		}
		receipt.Status, receipt.Verified, receipt.AutomaticPreviews, receipt.RepositoryPreviews = "verified", true, true, repository
		receipt.Proof = stages.PreviewVerification
		return receipt, nil
	}
	if dep.Status != state.DeployLive || dep.Kind != state.DeploymentKindPreview || !api.DeploymentReadinessComplete(dep.StageState) {
		return receipt, firstGitPreviewVerificationRequired()
	}
	if problem := s.checkFirstGitPreviewHead(ctx, p); problem != nil {
		return receipt, problem
	}
	var proof api.PreviewVerificationResponse
	if p.PR == 0 {
		// Repository previews retain proof during verification. Approval
		// reuses that receipt and checks that the default branch still matches.
		var stages state.StageState
		if json.Unmarshal(dep.StageState, &stages) != nil || stages.PreviewVerification == nil ||
			!stages.PreviewVerification.Verified || stages.PreviewVerification.CheckedPath != receipt.CheckPath ||
			!stages.PreviewVerification.Matches(app.Slug, receipt.CommitSHA, dep.ID) {
			return receipt, firstGitPreviewVerificationRequired()
		}
		proof = *stages.PreviewVerification
		receipt.Status, receipt.Verified, receipt.Proof = "verified", true, &proof
	} else {
		if problem := s.checkFirstGitPreviewResponse(r, acct, p, app, dep, &receipt); problem != nil {
			return receipt, problem
		}
		if !receipt.Verified {
			return receipt, firstGitPreviewVerificationRequired()
		}
		proof = api.PreviewVerificationResponse{RootSlug: app.Slug, CommitSHA: receipt.CommitSHA, DeploymentID: dep.ID,
			HTTPStatus: receipt.Verification.HTTPStatus, CheckedPath: receipt.CheckPath, ReviewURL: receipt.ReviewURL,
			CheckedAt: time.Now().UTC(), Verified: true}
	}
	if problem := s.checkFirstGitPreviewHead(ctx, p); problem != nil {
		return receipt, problem
	}
	set := state.PRPreviewSet{InstallationID: p.InstallID, RepoFullName: p.Repo, PRNumber: p.PR,
		CommitSHA: receipt.CommitSHA, RootAppID: app.ID, MemberAppIDs: []string{app.ID}}
	var base string
	if repository {
		base = p.Base
	}
	if err := store.EnableFirstGitPreviewAutomation(ctx, set, target, base, proof); err != nil {
		if errors.Is(err, state.ErrConflict) {
			return receipt, api.ErrSourceRefStale("the private preview or the pull request enrollment changed before approval")
		}
		return receipt, api.ErrCapacity("could not save the PR preview enrollment")
	}
	receipt.AutomaticPreviews, receipt.RepositoryPreviews = true, repository
	s.audit.Emit(ctx, "preview.automation_enabled", &acct.ID, map[string]any{
		"app_id": app.ID, "deployment_id": dep.ID, "pr_number": p.PR, "repository_id": p.RepoID, "repository_scope": repository,
	})
	return receipt, nil
}

func firstGitPreviewAlreadyEnabled(ctx context.Context, store state.FirstGitPreviewAutomationStore, p firstGitPreviewPlan, target state.FirstGitPreviewEnrollment, repository bool) (bool, error) {
	if repository {
		repositories, err := store.FirstGitPreviewRepositories(ctx, p.InstallID, p.Repo)
		for _, current := range repositories {
			if current.RepositoryID == p.RepoID && current.ParentID == target.ParentID &&
				current.BaseBranch == p.Base && current.CheckPath == target.CheckPath {
				return true, nil
			}
		}
		return false, err
	}
	enrollments, err := store.FirstGitPreviewEnrollments(ctx, p.InstallID, p.Repo, p.PR)
	for _, current := range enrollments {
		if current == target {
			return true, nil
		}
	}
	return false, err
}

func firstGitPreviewVerificationRequired() *api.Problem {
	return api.NewProblem(http.StatusConflict, "first_preview_verification_required", "Verified private preview required",
		"resume the first preview and verify its exact deployment before enabling automatic previews")
}

func (s *server) firstGitPreviewNativeCheckAllowed(ctx context.Context, app state.App) bool {
	acct, err := state.AppResourceAccount(ctx, s.store, app)
	return err == nil && s.capabilityEnabledFor("verification-contracts", acct, app)
}
