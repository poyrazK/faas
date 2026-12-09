package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getPreviewProduction(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	slug := r.PathValue("slug")
	parentSlug, number := api.ParsePRPreviewSlug(slug)
	query := r.URL.Query()
	repo, verificationPath := query.Get("repository"), query.Get("verification_path")
	if parentSlug == "" || repo != "" && !api.ValidAgentRepository(repo) {
		previewEnvironmentNotFound(w)
		return
	}
	if verificationPath != "" && !api.ValidPreviewReviewPath(verificationPath) {
		api.WriteProblem(w, api.ErrValidation("a preview verification path without a query is required"))
		return
	}
	parent, ok := s.loadApp(w, r, acct, parentSlug)
	if !ok {
		return
	}
	if parent.PreviewOfSlug != "" || parent.Status == state.AppDeleted {
		previewEnvironmentNotFound(w)
		return
	}
	if reviews, ok := s.store.(state.PreviewProductionReviewReader); ok {
		review, err := reviews.PreviewProductionReviewForPullRequest(r.Context(), parent, number, repo)
		if err == nil {
			out, err := s.retainedPreviewProduction(r.Context(), parent, review)
			if err == nil {
				out.PreviewVerificationPathMatches = verificationPath != "" && verificationPath == review.VerifiedPath
				writeJSON(w, http.StatusOK, out)
			} else {
				s.previewProductionReadError(w, r, err)
			}
			return
		}
		if !errors.Is(err, state.ErrNotFound) {
			s.previewProductionReadError(w, r, err)
			return
		}
	}

	preview, ok := s.loadPreviewForStatus(w, r, acct, slug)
	if !ok {
		return
	}
	if preview.PreviewOfSlug != parent.Slug || preview.PreviewPrNumber != number ||
		parent.AccountID != preview.AccountID || parent.OrgID != preview.OrgID {
		previewEnvironmentNotFound(w)
		return
	}
	reader, hasEnvironment := s.store.(state.PRPreviewEnvironmentReader)
	production, hasProduction := s.store.(state.PreviewProductionReader)
	if !hasEnvironment || !hasProduction {
		api.WriteProblem(w, api.ErrCapacity("preview production handoff is unavailable"))
		return
	}
	env, err := reader.PRPreviewEnvironmentByRoot(r.Context(), preview.ID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (env.Set.PRNumber != preview.PreviewPrNumber || env.Set.BranchFallback != "" ||
		repo != "" && !strings.EqualFold(repo, env.Set.RepoFullName)) {
		previewEnvironmentNotFound(w)
		return
	}
	if err == nil {
		var out api.PreviewProductionHandoff
		out, err = s.previewProductionHandoff(r.Context(), production, env, preview, parent, verificationPath)
		if err == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	s.previewProductionReadError(w, r, err)
}

func (s *server) previewProductionReadError(w http.ResponseWriter, r *http.Request, err error) {
	writeCustomerInternalProblem(w, r, s.log, "read preview production handoff",
		"Gregale could not read this preview's production handoff.", "Retry in a moment.", err)
}

func (s *server) previewProductionHandoff(ctx context.Context, reader state.PreviewProductionReader, env state.PRPreviewEnvironment, preview, parent state.App, verificationPath string) (api.PreviewProductionHandoff, error) {
	set := env.Set
	out := api.PreviewProductionHandoff{Preview: preview.Slug, App: parent.Slug, AppID: parent.ID, Repository: set.RepoFullName,
		PRNumber: set.PRNumber, PreviewCommitSHA: set.CommitSHA}
	status := func(value, summary string) (api.PreviewProductionHandoff, error) {
		out.Status, out.Summary = value, summary
		return out, nil
	}
	if root := env.Member(preview.ID); root != nil {
		out.PreviewDeploymentID = root.DeploymentID
		proof := set.ResponseVerification
		if proof.Verified && proof.Matches(preview.Slug, out.PreviewCommitSHA, out.PreviewDeploymentID) {
			out.PreviewVerifiedAt = &proof.CheckedAt
			out.PreviewVerificationPathMatches = verificationPath != "" && verificationPath == proof.CheckedPath
		}
		if len(env.Members) == 1 && api.ValidDeploymentResponseCheckID(out.PreviewDeploymentID) {
			id, err := reader.PassedPreviewRootBrowserCheck(ctx, preview.ID, set.CommitSHA, out.PreviewDeploymentID)
			if err != nil {
				return out, err
			}
			out.PreviewBrowserCheckID = id
		}
	}

	binding, err := s.store.GetGithubInstallBindingForApp(ctx, parent.ID, parent.AccountID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (binding.InstallID != set.InstallationID ||
		!strings.EqualFold(binding.RepoFullName, set.RepoFullName) || binding.ProductionBranch == "") {
		return status("target_unavailable", "The preview repository is no longer linked to this production app.")
	}
	if err != nil {
		return out, err
	}
	if parent.Type != state.AppTypeApp || !parent.AcceptsRequestInvocations() ||
		api.NormalizeAppVisibility(parent.Visibility) != api.AppVisibilityPublic || parent.AppProtocol == api.AppProtocolGRPC {
		return status("target_unavailable", "This production app does not support staged HTTP releases.")
	}
	out.ProductionBranch = binding.ProductionBranch
	provider, ok := s.githubd.(githubdgrpc.CIPullRequestService)
	if !ok {
		return status("merge_unavailable", "GitHub merge status is unavailable. Try again in a moment.")
	}
	pr, err := provider.GetCIPullRequest(ctx, parent.AccountID, set.InstallationID, set.RepoFullName, int64(set.PRNumber))
	if err != nil || !pr.Valid(int64(set.PRNumber)) || !strings.EqualFold(pr.BaseRepository, set.RepoFullName) ||
		binding.RepoID != 0 && binding.RepoID != pr.BaseRepositoryID {
		return status("merge_unavailable", "Gregale could not confirm this pull request with GitHub. Try again in a moment.")
	}
	if pr.BaseBranch != binding.ProductionBranch {
		return status("different_target", "This pull request targets a different branch from the production app.")
	}
	if !strings.EqualFold(pr.HeadSHA, set.CommitSHA) {
		return status("head_changed", "The recorded preview belongs to a different pull request head.")
	}
	if pr.State == "open" {
		return status("awaiting_merge", "Waiting for the pull request to merge.")
	}
	if !api.ValidSourceConfigurationCommit(pr.MergeCommitSHA) {
		return status("merge_unconfirmed", "GitHub has not confirmed a merge for this pull request.")
	}
	out.MergeCommitSHA = pr.MergeCommitSHA
	candidate, err := reader.PreviewProductionCandidate(ctx, set, binding, pr.MergeCommitSHA)
	if errors.Is(err, state.ErrNotFound) {
		return status("waiting_for_candidate", "The merge is confirmed. Waiting for its staged production deployment.")
	}
	if err != nil {
		return out, err
	}
	return s.previewProductionCandidateView(ctx, parent, out, candidate)
}

func (s *server) retainedPreviewProduction(ctx context.Context, parent state.App, review state.PreviewProductionReview) (api.PreviewProductionHandoff, error) {
	out := review.Handoff
	out.ReviewURL = "https://" + s.platformHost() + api.PreviewProductionReviewPath(parent.Slug, review.ID)
	if review.CandidateID == "" {
		out.Status, out.Summary = "waiting_for_candidate", "The merge is confirmed. Waiting for its staged production deployment."
		return out, nil
	}
	candidate, err := s.store.DeploymentByID(ctx, review.CandidateID)
	if errors.Is(err, state.ErrNotFound) || err == nil && candidate.AppID != parent.ID {
		out.Status, out.Summary = "candidate_unavailable", "The original production candidate is no longer available."
		out.Candidate = &api.PreviewProductionCandidate{DeploymentID: review.CandidateID, Revision: review.CandidateRevision,
			Phase: "unavailable", Summary: out.Summary}
		return out, nil
	}
	if err != nil {
		return out, err
	}
	return s.previewProductionCandidateView(ctx, parent, out, candidate)
}

func (s *server) previewProductionCandidateView(ctx context.Context, parent state.App, out api.PreviewProductionHandoff, candidate state.Deployment) (api.PreviewProductionHandoff, error) {
	out.Candidate = &api.PreviewProductionCandidate{DeploymentID: candidate.ID, Revision: candidate.Revision, URL: "https://" + s.platformHost() + "/dashboard/releases/" + candidate.ID}
	if candidate.DeletedAt != nil {
		out.Candidate.Phase, out.Candidate.Summary = "deleted", "The original production candidate was deleted."
		out.Status, out.Summary = "candidate_unavailable", out.Candidate.Summary
		return out, nil
	}
	timeline, err := s.releaseTimeline(ctx, parent, candidate)
	if err != nil {
		return out, err
	}
	out.Candidate.Phase, out.Candidate.Summary, out.Candidate.Evidence = timeline.Phase, timeline.Summary, timeline.Evidence
	if evidence := out.Candidate.Evidence; evidence != nil && evidence.NextAction != nil {
		action := evidence.NextAction
		if strings.HasPrefix(action.URL, "/dashboard/") {
			action.URL = "https://" + s.platformHost() + action.URL
		} else if action.Kind == api.ReleaseActionReviewPromotion && action.URL == "" {
			action.URL = out.Candidate.URL
		}
	}
	out.Status, out.Summary = "tracking_candidate", timeline.Summary
	return out, nil
}

func (s *server) renderPreviewProductionReview(w http.ResponseWriter, r *http.Request) {
	acct, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	reviews, supported := s.store.(state.PreviewProductionReviewReader)
	if err != nil || !supported {
		http.NotFound(w, r)
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if app.Status == state.AppDeleted || app.PreviewOfSlug != "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	review, err := reviews.PreviewProductionReviewByID(r.Context(), app, id.String())
	if errors.Is(err, state.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		renderProblem(w, s.log, err)
		return
	}
	out, err := s.retainedPreviewProduction(r.Context(), app, review)
	if err != nil {
		renderProblem(w, s.log, err)
		return
	}
	page := dashboard.Page{Title: "Pull request production review", Body: "preview_production_review",
		Account: dashboardAccountView(acct, 0), Data: out}
	if err := dashboard.Render(w, s.log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, s.log, err)
	}
}
