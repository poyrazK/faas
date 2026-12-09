package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/githubrepair"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) runGitHubRepairRequests(ctx context.Context, jobs *githubrepair.Store) {
	ticker := time.NewTicker(promotionCheckPoll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		s.runGitHubRepairRequestPass(ctx, jobs)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) runGitHubRepairRequestPass(ctx context.Context, jobs *githubrepair.Store) {
	comments, ok := s.githubd.(githubdgrpc.IssueCommentService)
	if !ok {
		return
	}
	work, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	job, err := jobs.Claim(work)
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err != nil {
		logCustomerFailure(s.log, "claim GitHub repair request", err)
		return
	}
	notice, again, err := s.advanceGitHubRepairRequest(work, jobs, &job)
	if err == nil && notice.body != "" && notice.body != job.LastNotice {
		marker := fmt.Sprintf("rollout-repair-%d-%d-%d", job.InstallationID, job.RepositoryID, job.PRNumber)
		_, err = comments.UpsertIssueComment(work, notice.account, job.InstallationID, job.Repository, int64(job.PRNumber), marker, notice.body)
	}
	if err != nil {
		logCustomerFailure(s.log, "process GitHub repair request", err)
		notice.body, again = job.LastNotice, time.Since(job.CreatedAt) < githubrepair.Lifetime
	}
	save, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	if err := jobs.CompletePass(save, job, notice.body, again); err != nil {
		logCustomerFailure(s.log, "checkpoint GitHub repair request", err)
	}
}

type githubRepairNotice struct {
	account string
	body    string
}

func (s *server) advanceGitHubRepairRequest(ctx context.Context, jobs *githubrepair.Store, job *githubrepair.Request) (githubRepairNotice, bool, error) {
	var noNotice githubRepairNotice
	if time.Since(job.CreatedAt) >= githubrepair.Lifetime {
		return noNotice, false, nil
	}
	patches, canQueue := s.store.(state.PromotionRepairPatchStore)
	receipts, canRead := s.store.(state.DeploymentPromotionReceiptStore)
	submissions, canReview := s.store.(state.PromotionRepairSubmissionStore)
	if !canQueue || !canRead || !canReview {
		return noNotice, false, nil
	}
	target, err := jobs.TargetForComment(ctx, job.Comment)
	if err != nil || target.AppID == "" || job.AppID != "" && target != job.Target {
		return noNotice, false, err
	}
	app, err := s.store.AppByID(ctx, target.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return noNotice, false, nil
	}
	if err != nil {
		return noNotice, false, err
	}
	receipt, err := receipts.DeploymentPromotionReceipt(ctx, app.ID, target.AttemptID)
	if err != nil {
		return noNotice, false, err
	}
	failure, err := s.savedPreviewRepairFailure(ctx, receipt, app.ID, target.AttemptID)
	if errors.Is(err, state.ErrNotFound) || err == nil && failure.ProductionVerificationPath() == "" {
		return noNotice, false, nil
	}
	if err != nil {
		return noNotice, false, err
	}
	sub := repairSubmissionContext{app: app, receipt: receipt, path: failure.ProductionVerificationPath(), store: submissions}
	if job.AppID == "" {
		pinned, err := s.pinGitHubRepairRequest(ctx, jobs, job, sub, target)
		if err != nil {
			return noNotice, false, err
		}
		if !pinned {
			return noNotice, false, nil
		}
	}
	var plan state.PromotionRepairPatchPlan
	if err := json.Unmarshal(job.Plan, &plan); err != nil {
		return noNotice, false, err
	}
	if plan.AppID != app.ID || plan.AccountID != app.AccountID || plan.InstallationID != job.InstallationID ||
		!strings.EqualFold(plan.Repository, job.Repository) || plan.PromotionAttempt != receipt.AttemptID || plan.Path != sub.path ||
		plan.PassingCommit == "" || !api.ValidDeploymentAttemptID(plan.ID) {
		return noNotice, false, nil
	}
	runID := plan.ID
	review, err := submissions.ReadPromotionRepairSubmission(ctx, receipt)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return noNotice, false, err
	}
	if review.GitHubRevalidationRunID != "" {
		runID = review.GitHubRevalidationRunID
	}
	refreshing := runID != plan.ID
	link := "https://" + s.platformHost() + api.ProductionRolloutAttemptPath(app.Slug, receipt.AttemptID)
	status := func(body string, again bool) (githubRepairNotice, bool, error) {
		return githubRepairNotice{account: app.AccountID, body: body + "\n\nRun `" + runID + "` · [Open in Gregale](" + link + ")"}, again, nil
	}
	run, err := patches.PromotionRepairPatch(ctx, receipt, runID)
	if errors.Is(err, state.ErrNotFound) && !refreshing {
		if _, err := patches.QueuePromotionRepairPatch(ctx, receipt, plan, api.PromotionRepairPatchRequest{Propose: true}); err != nil {
			return noNotice, false, err
		}
		return status("Gregale queued a repair proposal for this rollout.", true)
	}
	if err != nil {
		return noNotice, false, err
	}
	switch run.Status {
	case "queued", "running":
		if refreshing {
			return status("Gregale is revalidating the repair patch on the current production base.", true)
		}
		return status("Gregale queued a repair proposal for this rollout.", true)
	case "failed":
		if refreshing {
			if run.FailureCode == "patch_does_not_apply" {
				return status("The repair patch needs manual edits before it can apply to the new production base.", true)
			}
			return status("The repair patch did not pass validation on the new production base. Open Gregale for the sandbox result.", true)
		}
		return status("The repair proposal did not pass the sandbox check.", false)
	case "verified":
		submission, problem := s.gitHubRepairReview(ctx, sub, run)
		if problem != nil {
			if problem.Status >= 500 {
				return noNotice, false, errors.New("GitHub repair review unavailable")
			}
			return status("The proposal passed its sandbox check. Open Gregale to resolve the draft review.", true)
		}
		if submission.Status != api.RepairSubmissionDraft {
			if refreshing {
				return status("The refreshed repair is ready for a new draft review and approval.", true)
			}
			return status("The verified repair is ready for draft review and approval.", true)
		}
		repair := previewrepro.ProductionRepair{App: app.Slug, AppID: app.ID, PromotionAttemptID: receipt.AttemptID,
			Path: sub.path, Repository: submission.Repository, CommitSHA: plan.FailedCommit}
		fixTarget := previewrepro.ProductionFixTarget{App: app.Slug, PromotionAttemptID: receipt.AttemptID,
			PRNumber: submission.PRNumber, CommitSHA: submission.FixCommit, RegisteredPromotion: true}
		production, err := s.rolloutRepairProduction(ctx, app, repair, fixTarget)
		if err != nil {
			return noNotice, false, err
		}
		if production.MergeCommitSHA != "" || production.Status == "commit_changed" {
			link = "https://" + s.platformHost() + rolloutRepairPromotionPath(app.Slug, receipt.AttemptID)
			if proof := production.Verification; proof != nil {
				return status(fmt.Sprintf("Production GET `%s` returned HTTP %d from deployment `%s`.",
					production.Path, proof.HTTPStatus, proof.ObservedDeploymentID), false)
			}
			return status(rolloutRepairProductionStatus(production), production.Status != "superseded" && production.Status != "commit_changed")
		}
		proof, err := s.gitHubRepairPreview(ctx, jobs, target, app, submission)
		if err != nil {
			return noNotice, false, err
		}
		if proof == nil {
			return status("The repair draft is open. Gregale is waiting for its exact private preview check.", true)
		}
		preview := api.PreviewDeploymentReviewURL(s.platformHost(), proof.RootSlug, proof.DeploymentID)
		return status(fmt.Sprintf("The [exact private repair preview](%s) returned HTTP %d.", preview, proof.HTTPStatus), true)
	default:
		return noNotice, false, nil
	}
}

func (s *server) pinGitHubRepairRequest(ctx context.Context, jobs *githubrepair.Store, job *githubrepair.Request,
	sub repairSubmissionContext, target githubrepair.Target) (bool, error) {
	binding, problem := s.repairSubmissionBinding(ctx, sub, "")
	if problem != nil {
		if problem.Status >= 500 {
			return false, errors.New("GitHub repair binding unavailable")
		}
		return false, nil
	}
	if binding.InstallID != job.InstallationID || binding.RepoID != job.RepositoryID || !strings.EqualFold(binding.RepoFullName, job.Repository) {
		return false, nil
	}
	git, err := s.repairSubmissionProvider(ctx, sub.app, binding)
	if err != nil {
		return false, err
	}
	authorized, err := git.authorizeRepairMaintainer(ctx, job.Comment)
	if err != nil || !authorized {
		return false, err
	}
	account, err := s.store.AccountByID(ctx, sub.app.AccountID)
	if err != nil {
		return false, err
	}
	if s.repairPatchRunner == nil && (account.Plan == api.PlanFree || !s.sandboxAPI.RepairReady()) {
		return false, nil
	}
	plan, problem := s.planPromotionRepairPatch(ctx, sub, api.PromotionRepairPatchRequest{Propose: true})
	if problem != nil {
		if problem.Status >= 500 {
			return false, errors.New("GitHub repair proposal source unavailable")
		}
		return false, nil
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return false, err
	}
	ok, err := jobs.Pin(ctx, *job, target, raw)
	if ok {
		job.Target, job.Plan = target, raw
	}
	return ok, err
}

func (g repairSubmissionGitHub) authorizeRepairMaintainer(ctx context.Context, comment githubrepair.Comment) (bool, error) {
	var result struct {
		Permission string `json:"permission"`
		Role       string `json:"role_name"`
		User       struct {
			ID    int64  `json:"id"`
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"user"`
	}
	status, err := g.request(ctx, http.MethodGet, "/collaborators/"+url.PathEscape(comment.AuthorLogin)+"/permission", nil, &result)
	if status == http.StatusForbidden || status == http.StatusNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return result.User.ID == comment.AuthorID && result.User.Type == "User" && strings.EqualFold(result.User.Login, comment.AuthorLogin) &&
		(result.Permission == "admin" || result.Role == "maintain"), nil
}

func (s *server) gitHubRepairReview(ctx context.Context, sub repairSubmissionContext, run state.PromotionRepairPatchPlan) (state.PromotionRepairSubmissionPlan, *api.Problem) {
	unlock, err := sub.store.LockPromotionRepairSubmission(ctx, sub.receipt)
	if err != nil {
		return state.PromotionRepairSubmissionPlan{}, repairSubmissionUnavailable("could not reserve the repair review")
	}
	defer unlock(context.WithoutCancel(ctx))
	saved, err := sub.store.ReadPromotionRepairSubmission(ctx, sub.receipt)
	if err == nil {
		if saved.PublishBranch && !saved.AwaitingRevalidation() && saved.ValidationRunID == run.ID {
			return saved, nil
		}
		if !saved.PublishBranch || saved.Status != api.RepairSubmissionReview || !saved.AwaitingRevalidation() || saved.GitHubRevalidationRunID != run.ID {
			return saved, repairSubmissionChanged("another repair review is already saved")
		}
	}
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return saved, repairSubmissionUnavailable("could not read the repair review")
	}
	report := api.RepairSubmissionReport{ValidationRunID: run.ID, TestedSourceTree: run.TestedSourceTree, LocalHTTPStatus: run.FixedHTTP}
	if _, problem := s.saveRepairSubmission(ctx, sub, report); problem != nil {
		return saved, problem
	}
	saved, err = sub.store.ReadPromotionRepairSubmission(ctx, sub.receipt)
	if err != nil {
		return saved, repairSubmissionUnavailable("could not read the saved repair review")
	}
	return saved, nil
}

func (s *server) gitHubRepairPreview(ctx context.Context, jobs *githubrepair.Store, target githubrepair.Target,
	app state.App, submission state.PromotionRepairSubmissionPlan) (*api.PreviewVerificationResponse, error) {
	id, err := jobs.PreviewDeployment(ctx, target, submission.ReviewID)
	if err != nil || id == "" {
		return nil, err
	}
	slug, err := api.PRPreviewSlug(app.Slug, submission.PRNumber)
	if err != nil {
		return nil, err
	}
	preview, err := s.store.AppBySlug(ctx, slug)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	reader, ok := s.store.(state.PRPreviewEnvironmentReader)
	if !ok || preview.AccountID != app.AccountID || preview.OrgID != app.OrgID || preview.ProjectID != app.ProjectID ||
		preview.PreviewOfSlug != app.Slug || !preview.RequireAuthn || preview.PreviewPrState != state.PreviewPrStateOpen {
		return nil, nil
	}
	env, liveID, problem := selectPreviewVerification(ctx, reader, preview, submission.FixCommit)
	if problem != nil && problem.Status >= http.StatusInternalServerError {
		return nil, problem
	}
	if liveID != id || env.Set.InstallationID != submission.InstallationID ||
		!strings.EqualFold(env.Set.RepoFullName, submission.Repository) || len(env.Members) != 1 || env.Set.BranchFallback != "" {
		return nil, nil
	}
	deployment, err := s.store.DeploymentByID(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	proof := deployment.PromotionRepairPreviewProof()
	if proof == nil || proof.App != app.Slug || proof.AttemptID != target.AttemptID || proof.Response.CheckedPath != submission.Path ||
		!proof.Response.Matches(slug, submission.FixCommit, id) {
		return nil, nil
	}
	return &proof.Response, nil
}
