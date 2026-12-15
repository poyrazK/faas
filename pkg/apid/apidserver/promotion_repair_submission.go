package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/state"
)

type repairSubmissionContext struct {
	app     state.App
	receipt api.DeploymentPromotionReceipt
	path    string
	store   state.PromotionRepairSubmissionStore
}

type repairSubmissionOperation uint8

const (
	repairSubmissionPublish repairSubmissionOperation = iota
	repairSubmissionRecover
	repairSubmissionPublishHosted
)

func (s *server) loadRepairSubmission(w http.ResponseWriter, r *http.Request, acct state.Account) (repairSubmissionContext, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return repairSubmissionContext{}, false
	}
	return s.repairSubmissionForApp(w, r, app)
}

func (s *server) repairSubmissionForApp(w http.ResponseWriter, r *http.Request, app state.App) (repairSubmissionContext, bool) {
	var out repairSubmissionContext
	attempt := r.PathValue("attempt_id")
	if !api.ValidDeploymentAttemptID(attempt) {
		api.WriteProblem(w, api.ErrValidation("provide the original failed promotion attempt"))
		return out, false
	}
	receipts, hasReceipts := s.store.(state.DeploymentPromotionReceiptStore)
	store, hasSubmissions := s.store.(state.PromotionRepairSubmissionStore)
	if !hasReceipts || !hasSubmissions {
		api.WriteProblem(w, repairSubmissionUnavailable("hosted repair submission is unavailable"))
		return out, false
	}
	receipt, err := receipts.DeploymentPromotionReceipt(r.Context(), app.ID, attempt)
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such failed promotion")
		return out, false
	}
	if err != nil {
		api.WriteProblem(w, repairSubmissionUnavailable("could not read the original promotion"))
		return out, false
	}
	proof, err := s.promotionRepairFailure(r.Context(), receipt, app.ID, attempt)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, repairSubmissionUnavailable("could not read the original rollout outcome"))
		return out, false
	}
	path := proof.ProductionVerificationPath()
	if err != nil || path == "" {
		s.notFound(w, "no attributed production failure for this repair")
		return out, false
	}
	return repairSubmissionContext{app: app, receipt: receipt, path: path, store: store}, true
}

func (s *server) promotionRepairSubmission(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	sub, ok := s.loadRepairSubmission(w, r, acct)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		plan, err := sub.store.ReadPromotionRepairSubmission(r.Context(), sub.receipt)
		switch {
		case errors.Is(err, state.ErrNotFound):
			s.notFound(w, "no saved repair submission")
		case err != nil:
			api.WriteProblem(w, repairSubmissionUnavailable("could not read the saved repair submission"))
		default:
			writeJSON(w, http.StatusOK, s.repairSubmissionView(r.Context(), sub, plan))
		}
		return
	}
	var report api.RepairSubmissionReport
	if !httpkit.DecodeJSONLimit(w, r, &report, 2048) {
		return
	}
	if report.ValidationRunID != "" {
		if report.TestedSourceTree != "" || report.LocalHTTPStatus != 0 || !api.ValidDeploymentAttemptID(report.ValidationRunID) {
			api.WriteProblem(w, api.ErrValidation("select either hosted repair validation or a local checked tree"))
			return
		}
		store, ok := s.store.(state.PromotionRepairPatchStore)
		if !ok {
			api.WriteProblem(w, repairSubmissionUnavailable("hosted repair validation is unavailable"))
			return
		}
		run, err := store.PromotionRepairPatch(r.Context(), sub.receipt, report.ValidationRunID)
		if err != nil || run.Status != "verified" || run.Path != sub.path || run.AppID != sub.app.ID {
			api.WriteProblem(w, repairSubmissionChanged("A verified hosted run for this exact repair is required."))
			return
		}
		report.TestedSourceTree, report.LocalHTTPStatus = run.TestedSourceTree, run.FixedHTTP
	}
	if !isHostedRepairReport(report) && !validRepairSubmissionReport(report) {
		api.WriteProblem(w, api.ErrValidation("provide a pushed repair branch, fix commit, tested Git tree and successful local GET status"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
	defer cancel()
	release, err := sub.store.LockPromotionRepairSubmission(ctx, sub.receipt)
	if err != nil {
		api.WriteProblem(w, repairSubmissionUnavailable("could not reserve the repair submission"))
		return
	}
	defer release(context.WithoutCancel(ctx))
	plan, problem := s.saveRepairSubmission(ctx, sub, report)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func validRepairSubmissionReport(report api.RepairSubmissionReport) bool {
	return api.ValidGitHubPushBranch(report.Branch) && !strings.HasPrefix(report.Branch, "/") &&
		!strings.HasSuffix(report.Branch, "/") && !strings.Contains(report.Branch, "..") &&
		!strings.Contains(report.Branch, "//") && !strings.ContainsAny(report.Branch, ":\\") &&
		api.ValidSourceConfigurationCommit(report.FixCommit) && api.ValidSourceConfigurationCommit(report.TestedSourceTree) &&
		report.LocalHTTPStatus >= 200 && report.LocalHTTPStatus < 300
}

func (s *server) repairSubmissionBinding(ctx context.Context, sub repairSubmissionContext, fix string) (state.GitHubBinding, *api.Problem) {
	var empty state.GitHubBinding
	failed, err := s.store.DeploymentByID(ctx, sub.receipt.DeploymentID)
	if err != nil {
		return empty, repairSubmissionUnavailable("could not read the failing release")
	}
	repository, pinned := apihostingreceipt.PinnedPreviewRepository(api.DeploymentResponse{
		Kind: string(failed.Kind), SourceURL: failed.SourceURL, CommitSHA: failed.CommitSHA,
	})
	if !pinned || failed.AppID != sub.app.ID || failed.Scope != api.DefaultEnvScope || failed.Kind != state.DeploymentKindGitHub {
		return empty, repairSubmissionChanged("The failing release must belong to the app's GitHub repository.")
	}
	if failed.CommitSHA == fix {
		return empty, repairSubmissionChanged("The pushed fix must differ from the failing commit.")
	}
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, sub.app.ID, sub.app.AccountID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (!strings.EqualFold(binding.RepoFullName, repository) ||
		binding.BindingID == "" || binding.InstallID <= 0 || binding.RepoID <= 0 || !api.ValidGitHubPushBranch(binding.ProductionBranch)) {
		return empty, repairSubmissionChanged("The failing repository must have a current GitHub production binding.")
	}
	if err != nil {
		return empty, repairSubmissionUnavailable("could not read the app's GitHub connection")
	}
	return binding, nil
}

func (s *server) saveRepairSubmission(ctx context.Context, sub repairSubmissionContext, report api.RepairSubmissionReport) (api.PromotionRepairSubmission, *api.Problem) {
	var out api.PromotionRepairSubmission
	old, err := sub.store.ReadPromotionRepairSubmission(ctx, sub.receipt)
	if err == nil && old.Status != api.RepairSubmissionReview {
		if old.RepairSubmissionReport == report ||
			old.PublishBranch && isHostedRepairReport(report) && old.ValidationRunID == report.ValidationRunID {
			return s.repairSubmissionView(ctx, sub, old), nil
		}
		return out, repairSubmissionChanged("Resume the existing repair submission before reviewing another fix.")
	}
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return out, repairSubmissionUnavailable("could not read the existing repair submission")
	}
	if old.AwaitingRevalidation() && report.ValidationRunID == old.ValidationRunID {
		return out, repairSubmissionChanged("This review was superseded by a repair revalidation. Open the current repair review.")
	}
	binding, problem := s.repairSubmissionBinding(ctx, sub, report.FixCommit)
	if problem != nil {
		return out, problem
	}
	if report.Branch == binding.ProductionBranch {
		return out, repairSubmissionChanged("Choose a pushed repair branch separate from the production branch.")
	}
	git, err := s.repairSubmissionProvider(ctx, sub.app, binding)
	if err != nil {
		return out, repairSubmissionUnavailable("could not authorize the app's GitHub connection")
	}
	plan := state.PromotionRepairSubmissionPlan{BindingID: binding.BindingID, InstallationID: binding.InstallID, RepositoryID: binding.RepoID,
		PromotionRepairSubmission: api.PromotionRepairSubmission{RepairSubmissionReport: report,
			App: sub.app.Slug, PromotionAttemptID: sub.receipt.AttemptID, Path: sub.path,
			Repository: binding.RepoFullName, BaseBranch: binding.ProductionBranch, Status: api.RepairSubmissionReview}}
	if isHostedRepairReport(report) && report.ValidationRunID == old.GitHubRevalidationRunID {
		plan.GitHubRevalidationRunID = old.GitHubRevalidationRunID
	}
	if report.ValidationRunID != "" {
		store := s.store.(state.PromotionRepairPatchStore)
		run, err := store.PromotionRepairPatch(ctx, sub.receipt, report.ValidationRunID)
		if err != nil || run.BindingID != plan.BindingID || run.InstallationID != plan.InstallationID ||
			run.BaseBranch != plan.BaseBranch || !strings.EqualFold(run.Repository, plan.Repository) {
			return out, repairSubmissionChanged("The app's GitHub connection changed after hosted validation.")
		}
		plan.BaseCommit = run.BaseCommit
		if isHostedRepairReport(report) {
			if problem := s.prepareHostedRepairReview(ctx, sub, git, run, &plan); problem != nil {
				return out, problem
			}
		}
	}
	if !plan.PublishBranch {
		if problem := git.reviewedChanges(ctx, &plan); problem != nil {
			return out, problem
		}
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return out, repairSubmissionUnavailable("could not identify the repair review")
	}
	sum := sha256.Sum256(append([]byte(sub.receipt.RequestHash+":repair-submission:"), raw...))
	plan.ReviewID = hex.EncodeToString(sum[:])
	err = sub.store.SavePromotionRepairSubmission(ctx, sub.receipt, plan)
	if errors.Is(err, state.ErrReleaseReviewChanged) {
		return out, repairSubmissionChanged("The failed promotion already has a registered draft or a submission in progress.")
	}
	if err != nil {
		return out, repairSubmissionUnavailable("could not save the repair review")
	}
	return s.repairSubmissionView(ctx, sub, plan), nil
}

func (s *server) applyPromotionRepairSubmission(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	sub, ok := s.loadRepairSubmission(w, r, acct)
	if !ok {
		return
	}
	var apply api.RepairSubmissionApply
	if !httpkit.DecodeJSONLimit(w, r, &apply, 1024) {
		return
	}
	if !validRepairReviewID(apply.ReviewID) {
		api.WriteProblem(w, api.ErrValidation("provide the saved repair review ID"))
		return
	}
	operation := repairSubmissionPublish
	if strings.HasSuffix(r.Pattern, "/recover") {
		operation = repairSubmissionRecover
	}
	plan, problem := s.runRepairSubmission(r.Context(), sub, apply.ReviewID, operation)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func validRepairReviewID(reviewID string) bool {
	if len(reviewID) != 64 || strings.ToLower(reviewID) != reviewID {
		return false
	}
	_, err := hex.DecodeString(reviewID)
	return err == nil
}

func (s *server) runRepairSubmission(ctx context.Context, sub repairSubmissionContext, reviewID string, operation repairSubmissionOperation) (api.PromotionRepairSubmission, *api.Problem) {
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	release, err := sub.store.LockPromotionRepairSubmission(ctx, sub.receipt)
	if err != nil {
		return api.PromotionRepairSubmission{}, repairSubmissionUnavailable("could not reserve the repair submission")
	}
	defer release(context.WithoutCancel(ctx))
	if operation == repairSubmissionRecover {
		return s.recoverRepairSubmission(ctx, sub, reviewID)
	}
	return s.publishRepairSubmission(ctx, sub, reviewID, operation == repairSubmissionPublishHosted)
}

func (s *server) recoverRepairSubmission(ctx context.Context, sub repairSubmissionContext, reviewID string) (api.PromotionRepairSubmission, *api.Problem) {
	var out api.PromotionRepairSubmission
	plan, err := sub.store.ReadPromotionRepairSubmission(ctx, sub.receipt)
	if errors.Is(err, state.ErrNotFound) || err == nil && (plan.ReviewID != reviewID || plan.App != sub.app.Slug ||
		plan.Path != sub.path || plan.Status == api.RepairSubmissionReview) {
		return out, repairSubmissionChanged("There is no started draft submission for this review.")
	}
	if err != nil {
		return out, repairSubmissionUnavailable("could not read the saved repair review")
	}
	if plan.Status == api.RepairSubmissionDraft {
		return plan.PromotionRepairSubmission, nil
	}
	if plan.PublishBranch {
		return s.publishHostedRepair(ctx, sub, plan)
	}
	git, problem := s.repairSubmissionGitForPlan(ctx, sub, plan)
	if problem != nil {
		return out, problem
	}
	found, err := git.draft(ctx, plan)
	if err != nil {
		return out, repairSubmissionUnavailable("could not look up the repair branch's draft pull request")
	}
	if len(found) == 0 {
		return plan.PromotionRepairSubmission, nil
	}
	if len(found) != 1 || !matchesRepairSubmissionDraft(found[0], plan) {
		return out, repairSubmissionChanged("The repair branch has a different pull request from the approved submission.")
	}
	return s.recordPublishedRepair(ctx, sub, plan, found[0])
}

func (s *server) publishRepairSubmission(ctx context.Context, sub repairSubmissionContext, reviewID string, hostedOnly bool) (api.PromotionRepairSubmission, *api.Problem) {
	var out api.PromotionRepairSubmission
	plan, err := sub.store.ReadPromotionRepairSubmission(ctx, sub.receipt)
	if errors.Is(err, state.ErrNotFound) || err == nil && (plan.ReviewID != reviewID || plan.App != sub.app.Slug || plan.Path != sub.path) {
		return out, repairSubmissionChanged("Review the current repair submission before publishing.")
	}
	if err != nil {
		return out, repairSubmissionUnavailable("could not read the saved repair review")
	}
	if hostedOnly && !plan.PublishBranch {
		return out, repairSubmissionChanged("A hosted verified patch is required for dashboard publication.")
	}
	if plan.AwaitingRevalidation() {
		return out, repairSubmissionChanged("The patch is being revalidated. Approve the refreshed repair review before publishing.")
	}
	if plan.Status == api.RepairSubmissionDraft {
		return plan.PromotionRepairSubmission, nil
	}
	if plan.PublishBranch {
		return s.publishHostedRepair(ctx, sub, plan)
	}
	git, problem := s.repairSubmissionGitForPlan(ctx, sub, plan)
	if problem != nil {
		return out, problem
	}
	pr, problem := s.findOrPublishRepairDraft(ctx, sub, plan, git)
	if problem != nil {
		return out, problem
	}
	return s.recordPublishedRepair(ctx, sub, plan, pr)
}

func (s *server) repairSubmissionGitForPlan(ctx context.Context, sub repairSubmissionContext, plan state.PromotionRepairSubmissionPlan) (repairSubmissionGitHub, *api.Problem) {
	var out repairSubmissionGitHub
	binding, problem := s.repairSubmissionBinding(ctx, sub, plan.FixCommit)
	if problem != nil {
		return out, problem
	}
	if binding.BindingID != plan.BindingID || binding.InstallID != plan.InstallationID || binding.RepoID != plan.RepositoryID ||
		binding.ProductionBranch != plan.BaseBranch || !strings.EqualFold(binding.RepoFullName, plan.Repository) {
		return out, repairSubmissionChanged("The app's GitHub connection changed after review.")
	}
	out, err := s.repairSubmissionProvider(ctx, sub.app, binding)
	if err != nil {
		return out, repairSubmissionUnavailable("could not authorize the app's GitHub connection")
	}
	return out, nil
}

func (s *server) findOrPublishRepairDraft(ctx context.Context, sub repairSubmissionContext, plan state.PromotionRepairSubmissionPlan, git repairSubmissionGitHub) (replayDraftGitHubPR, *api.Problem) {
	var pr replayDraftGitHubPR
	found, err := git.draft(ctx, plan)
	if err != nil {
		return pr, repairSubmissionUnavailable("could not look up the repair branch's draft pull request")
	}
	if len(found) != 0 {
		if len(found) != 1 || plan.Status != api.RepairSubmissionPending || !matchesRepairSubmissionDraft(found[0], plan) {
			return pr, repairSubmissionChanged("The repair branch already has a pull request outside this reviewed submission.")
		}
		return found[0], nil
	}
	// GitHub refuses a second open PR for the same head and base. Reuse
	// those exact refs and the review marker after checking the branch's PRs.
	base, err := git.head(ctx, plan.BaseBranch)
	if err != nil {
		return pr, repairSubmissionUnavailable("could not recheck the production branch")
	}
	var head string
	if plan.PublishBranch {
		head, err = git.repairRef(ctx, plan.Branch)
	} else {
		head, err = git.head(ctx, plan.Branch)
	}
	if err != nil {
		return pr, repairSubmissionUnavailable("could not recheck the repair branch")
	}
	if base != plan.BaseCommit || head != plan.FixCommit {
		return pr, repairSubmissionChanged("The production base or repair head changed. Verify the updated fix and review it again.")
	}
	if err := sub.store.StartPromotionRepairSubmission(ctx, sub.receipt, plan.ReviewID); err != nil {
		if errors.Is(err, state.ErrReleaseReviewChanged) {
			return pr, repairSubmissionChanged("Another repair submission or draft became active.")
		}
		return pr, repairSubmissionUnavailable("could not record the publication attempt")
	}
	proof := "CLI-tested"
	if plan.ValidationRunID != "" {
		proof = "Hosted-verified"
	}
	input := map[string]any{"title": "Repair production failure in " + plan.App, "head": plan.Branch, "base": plan.BaseBranch, "draft": true,
		"body": "Repairs Gregale promotion `" + plan.PromotionAttemptID + "`.\n\n" + proof + " Git tree `" + plan.TestedSourceTree + "`.\n\n" + repairSubmissionMarker(plan)}
	status, err := git.request(ctx, http.MethodPost, "/pulls", input, &pr)
	if err == nil && matchesRepairSubmissionDraft(pr, plan) {
		return pr, nil
	}
	found, err = git.draft(ctx, plan)
	if err == nil && len(found) == 1 && matchesRepairSubmissionDraft(found[0], plan) {
		return found[0], nil
	}
	if err == nil && len(found) > 0 {
		return pr, repairSubmissionChanged("GitHub returned a draft with a different base, head, or review.")
	}
	if status == http.StatusForbidden || status == http.StatusUnauthorized {
		if !plan.PublishBranch {
			if err := sub.store.ResetPromotionRepairSubmission(ctx, sub.receipt, plan.ReviewID); err != nil {
				return pr, repairSubmissionUnavailable("could not update the saved review after GitHub refused the request")
			}
		}
		return pr, api.NewProblem(http.StatusForbidden, "github_pull_request_write_required", "GitHub draft permission required",
			"The connected GitHub installation needs pull request write access to publish a draft.")
	}
	return pr, repairSubmissionUnavailable("GitHub has not confirmed the draft. Reopen the same submission to reconcile it")
}

func (s *server) recordPublishedRepair(ctx context.Context, sub repairSubmissionContext, plan state.PromotionRepairSubmissionPlan, pr replayDraftGitHubPR) (api.PromotionRepairSubmission, *api.Problem) {
	plan.Status = api.RepairSubmissionDraft
	plan.PRNumber = pr.Number
	plan.PullRequestURL = "https://github.com/" + plan.Repository + "/pull/" + strconv.Itoa(pr.Number)
	draft := api.RegressionIncidentRepair{Repository: plan.Repository, RegressionRepairRegistration: api.RegressionRepairRegistration{
		PRNumber: pr.Number, FixCommit: plan.FixCommit, BaseCommit: plan.BaseCommit, TestedSourceTree: plan.TestedSourceTree,
	}}
	err := sub.store.FinishPromotionRepairSubmission(ctx, sub.receipt, plan, draft)
	if errors.Is(err, state.ErrReleaseReviewChanged) {
		return api.PromotionRepairSubmission{}, repairSubmissionChanged("A different draft was registered on this promotion.")
	}
	if err != nil {
		return api.PromotionRepairSubmission{}, repairSubmissionUnavailable("the draft exists. Reopen the same submission to complete registration")
	}
	return plan.PromotionRepairSubmission, nil
}

func repairSubmissionChanged(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeReleaseReviewChanged, "Repair submission changed", detail)
}

func repairSubmissionUnavailable(detail string) *api.Problem {
	return api.ErrCapacity(detail)
}
