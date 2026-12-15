package apidserver

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/previewset"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	dashboardRepairDraftRoute         = "POST /dashboard/apps/{slug}/rollouts/{attempt_id}/repair-draft"
	dashboardRepairDraftCookie        = "faas_csrf_rollout_repair_draft"
	dashboardRepairRevalidationRoute  = "POST /dashboard/apps/{slug}/rollouts/{attempt_id}/revalidate-repair"
	dashboardRepairRevalidationCookie = "faas_csrf_rollout_revalidation"
)

func dashboardRepairDraftAction(appID, attemptID, reviewID string) string {
	return "rollout_repair_draft:" + appID + ":" + attemptID + ":" + reviewID
}

func dashboardRepairRevalidationAction(appID, attemptID, reviewID string) string {
	return "rollout_revalidation:" + appID + ":" + attemptID + ":" + reviewID
}

func (s *server) dashboardPublishRepairDraft(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	owner := actor
	app, err := s.store.AppBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || !dashboardAppOwner(r, &owner, app) {
		http.NotFound(w, r)
		return
	}
	attempt := r.PathValue("attempt_id")
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	err = r.ParseForm()
	reviews := r.PostForm["review_id"]
	if err != nil || !api.ValidDeploymentAttemptID(attempt) || len(reviews) != 1 || !validRepairReviewID(reviews[0]) {
		api.WriteProblem(w, api.ErrValidation("reload the failed rollout and choose its saved repair review"))
		return
	}
	review := reviews[0]
	revalidate := r.Pattern == dashboardRepairRevalidationRoute
	action, cookie := dashboardRepairDraftAction(app.ID, attempt, review), dashboardRepairDraftCookie
	if revalidate {
		action, cookie = dashboardRepairRevalidationAction(app.ID, attempt, review), dashboardRepairRevalidationCookie
	}
	if !s.verifyDashboardConfigCSRF(w, r, action, cookie, actor.ID) {
		return
	}
	sub, ok := s.repairSubmissionForApp(w, r, app)
	if !ok {
		return
	}
	query := url.Values{"rollout_attempt": {attempt}}
	if revalidate {
		if _, problem := s.revalidateGitHubRepair(r.Context(), sub, review); problem != nil {
			if problem.Code == "repair_base_current" {
				query.Set("repair_notice", "base_current")
			} else {
				query.Set("repair_notice", "revalidate")
			}
		}
	} else if _, problem := s.runRepairSubmission(r.Context(), sub, review, repairSubmissionPublishHosted); problem != nil {
		switch problem.Code {
		case api.CodeReleaseReviewChanged:
			query.Set("repair_notice", "changed")
		case "github_repair_write_required":
			query.Set("repair_notice", "permissions")
		default:
			query.Set("repair_notice", "retry")
		}
	}
	http.Redirect(w, r, dashboardRolloutHistoryPath(app.Slug, query), http.StatusSeeOther)
}

func (s *server) dashboardRolloutRepair(w http.ResponseWriter, r *http.Request, app state.App, row api.ProductionRolloutHistoryEntry) *dashboard.ProductionRolloutRepairView {
	if row.SavedPreviewRepairFailure() == nil {
		return nil
	}
	actor, ok := AccountFrom(r.Context())
	if !ok {
		return nil
	}
	const route = "GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair"
	if _, problem := appaccess.AuthorizeRoute(r.Clone(r.Context()), s.store, nil, actor, app, route); problem != nil {
		return nil
	}
	ctx := r.Context()
	receipts, canRead := s.store.(state.DeploymentPromotionReceiptStore)
	drafts, canTrack := s.store.(state.PromotionRepairDraftStore)
	if !canRead || !canTrack {
		return nil
	}
	receipt, err := receipts.DeploymentPromotionReceipt(ctx, app.ID, row.PromotionAttemptID)
	if err != nil || receipt.AppID != app.ID || receipt.MatchSavedPreviewRepairFailure(row) == nil {
		return nil
	}
	candidate, err := s.store.DeploymentByID(ctx, row.DeploymentID)
	if err != nil || candidate.AppID != app.ID || candidate.Kind != state.DeploymentKindGitHub {
		return nil
	}
	repo, pinned := apihostingreceipt.PinnedPreviewRepository(api.DeploymentResponse{
		Kind: string(candidate.Kind), SourceURL: candidate.SourceURL, CommitSHA: candidate.CommitSHA,
	})
	if !pinned {
		return nil
	}
	repair := previewrepro.ProductionRepair{App: app.Slug, AppID: app.ID, PromotionAttemptID: row.PromotionAttemptID,
		Path: row.Path, Repository: repo, CommitSHA: candidate.CommitSHA}
	view := &dashboard.ProductionRolloutRepairView{StartCommand: repair.Handoff().StartRepairCommand,
		ResumeCommand: fmt.Sprintf("gregale release submit-fix --app %s --from-promotion %s --status",
			safetext.ShellSingleQuote(app.Slug), row.PromotionAttemptID)}
	if submissions, ok := s.store.(state.PromotionRepairSubmissionStore); ok {
		if plan, err := submissions.ReadPromotionRepairSubmission(ctx, receipt); err == nil && plan.Path == row.Path && plan.App == app.Slug &&
			plan.PromotionAttemptID == row.PromotionAttemptID && strings.EqualFold(plan.Repository, repo) {
			submission := s.repairSubmissionView(ctx, repairSubmissionContext{app: app, receipt: receipt, path: row.Path, store: submissions}, plan)
			view.Submission = &submission
			view.AwaitingRevalidation = plan.AwaitingRevalidation()
			repairPath := "/dashboard/apps/" + url.PathEscape(app.Slug) + "/rollouts/" + url.PathEscape(row.PromotionAttemptID)
			if submission.CanRevalidate {
				if _, problem := appaccess.AuthorizeRoute(r.Clone(ctx), s.store, nil, actor, app, dashboardRepairRevalidationRoute); problem == nil {
					csrfAction := dashboardRepairRevalidationAction(app.ID, row.PromotionAttemptID, plan.ReviewID)
					if token, err := s.issueDashboardFormToken(w, csrfAction, dashboardRepairRevalidationCookie, actor.ID); err == nil {
						w.Header().Set("Cache-Control", "no-store")
						view.RevalidateURL, view.RevalidateCSRF = repairPath+"/revalidate-repair", token
					}
				}
			}
			action := ""
			switch plan.Status {
			case api.RepairSubmissionReview:
				action = "--apply"
			case api.RepairSubmissionPending:
				action = "--recover"
			}
			if action != "" && !view.AwaitingRevalidation {
				view.PublishCommand = fmt.Sprintf("gregale release submit-fix --hosted --app %s --from-promotion %s %s %s",
					safetext.ShellSingleQuote(app.Slug), row.PromotionAttemptID, action, safetext.ShellSingleQuote(plan.ReviewID))
				if plan.PublishBranch && (plan.Status == api.RepairSubmissionPending || submission.Patch != "") {
					_, problem := appaccess.AuthorizeRoute(r.Clone(ctx), s.store, nil, actor, app, dashboardRepairDraftRoute)
					if problem == nil {
						csrfAction := dashboardRepairDraftAction(app.ID, row.PromotionAttemptID, plan.ReviewID)
						if token, err := s.issueDashboardFormToken(w, csrfAction, dashboardRepairDraftCookie, actor.ID); err == nil {
							w.Header().Set("Cache-Control", "no-store")
							view.PublishCSRF = token
							view.PublishURL = repairPath + "/repair-draft"
						}
					}
				}
			}
		}
	}
	if draft, err := drafts.PromotionRepairDraft(ctx, receipt); err == nil {
		if target, err := previewrepro.RegisteredPromotionFix(repair, draft); err == nil {
			view.PullRequest = fmt.Sprintf("https://github.com/%s/pull/%d", repo, draft.PRNumber)
			s.dashboardRolloutRepairPreview(ctx, r, actor, app, repair, target, view)
			fix, err := s.rolloutRepairProduction(ctx, app, repair, target)
			if err == nil && (fix.MergeCommitSHA != "" || fix.Status == "commit_changed") {
				view.Production = &dashboard.RolloutRepairProductionView{
					Status: rolloutRepairProductionStatus(fix), ReviewURL: rolloutRepairPromotionPath(app.Slug, row.PromotionAttemptID),
					CanReview:        fix.CanReview() || rolloutRepairNeedsApproval(fix),
					PromotionAttempt: fix.PromotionAttemptID, Verification: fix.Verification,
				}
			}
		}
	}
	if view.PullRequest == "" {
		switch r.URL.Query().Get("repair_notice") {
		case "changed":
			view.PublishNotice = "The production base or repair review changed. Verify the patch on the current base and review it again."
		case "permissions":
			view.PublishNotice = "GitHub refused to publish the repair. Check the GitHub App’s write access and repository rules."
		case "retry":
			view.PublishNotice = "GitHub draft publication could not be confirmed. Try again from this review."
		case "base_current":
			view.PublishNotice = "The production base is current. The saved review is ready for approval."
		case "revalidate":
			view.PublishNotice = "Revalidation could not start. Reload the review and check the current production base."
		}
	}
	return view
}

func (s *server) dashboardRolloutRepairPreview(ctx context.Context, r *http.Request, actor state.Account, app state.App,
	repair previewrepro.ProductionRepair, target previewrepro.ProductionFixTarget, view *dashboard.ProductionRolloutRepairView) {
	view.PreviewStatus = "Waiting for the private fix preview."
	slug, err := api.PRPreviewSlug(app.Slug, target.PRNumber)
	if err != nil {
		return
	}
	preview, err := s.store.AppBySlug(ctx, slug)
	if err != nil || preview.AccountID != app.AccountID || preview.OrgID != app.OrgID || preview.ProjectID != app.ProjectID ||
		preview.PreviewOfSlug != app.Slug || preview.PreviewPrNumber != target.PRNumber || preview.PreviewPrState != state.PreviewPrStateOpen {
		return
	}
	const route = "GET /v1/preview/{slug}/environment"
	if _, problem := appaccess.AuthorizeRoute(r.Clone(ctx), s.store, nil, actor, preview, route); problem != nil {
		return
	}
	reader, ok := s.store.(state.PRPreviewEnvironmentReader)
	if !ok {
		return
	}
	env, err := reader.PRPreviewEnvironmentByRoot(ctx, preview.ID)
	if err != nil || env.Set.RootAppID != preview.ID || env.Set.PRNumber != target.PRNumber || env.Set.Closed ||
		!strings.EqualFold(env.Set.RepoFullName, repair.Repository) || len(env.Members) != 1 {
		return
	}
	if env.Set.CommitSHA != target.CommitSHA || env.Set.MemberCommit(preview.ID) != target.CommitSHA {
		view.PreviewStatus = "The pull request head changed. Review the new commit and verify its preview."
		return
	}
	result := previewset.EvaluateSet(env.Set.PRNumber, preview.ID, env.Members, env.Set.SetupError)
	member := env.Member(preview.ID)
	if member == nil || result.Phase != previewset.PhaseLive || !api.ValidDeploymentResponseCheckID(member.DeploymentID) {
		return
	}
	check := previewrepro.ProductionFixPreview{Preview: slug, FixCommit: target.CommitSHA, Path: repair.Path,
		DeploymentID: member.DeploymentID, Status: "awaiting_verification"}
	view.PreviewURL = api.PreviewDeploymentReviewURL(s.platformHost(), slug, member.DeploymentID)
	view.PreviewStatus = "The exact fix preview is ready for verification."
	response := api.PreviewEnvironmentStatusResponse{RootSlug: slug, Phase: result.Phase, Ready: true}
	if proof := s.previewEnvironmentDiagnosis(ctx, preview.ID, response, env, result, repair.Path).Verification; proof != nil &&
		proof.Matches(slug, target.CommitSHA, member.DeploymentID) && proof.CheckedPath == repair.Path {
		view.Verification = proof
		check.Status = "failed"
		if proof.Verified && proof.HTTPStatus >= 200 && proof.HTTPStatus < 300 {
			check.Status = "verified"
			view.PreviewStatus = "The exact fix preview passed verification."
		} else {
			view.PreviewStatus = "The original GET failed on the fix preview."
		}
	}
	view.VerifyCommand = check.VerifyCommand()
}
