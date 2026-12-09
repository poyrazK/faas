package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	dashboardRepairPromotionGet    = "GET /dashboard/apps/{slug}/rollouts/{attempt_id}/repair-promotion"
	dashboardRepairPromotionPost   = "POST /dashboard/apps/{slug}/rollouts/{attempt_id}/repair-promotion"
	dashboardRepairPromotionCookie = "faas_csrf_repair_promotion"
)

type dashboardRepairPromotionView struct {
	App, OriginalURL, Action, ApprovalURL, Status, Payload, Intent, CSRF string
	StagedHTTP                                                           int
	Fix                                                                  previewrepro.ProductionFixRelease
}

func dashboardRepairPromotionAction(appID, hash, intent string) string {
	return "repair_promotion:" + appID + ":" + hash + ":" + intent
}

func dashboardRepairPromotionChanged() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeReleaseReviewChanged, "Repair promotion review changed",
		"Reopen the repair promotion and review the current staged release.")
}

func (s *server) dashboardRepairPromotion(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	actor, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	owner := actor
	app, err := s.store.AppBySlug(r.Context(), r.PathValue("slug"))
	attempt := r.PathValue("attempt_id")
	if err != nil || !dashboardAppOwner(r, &owner, app) || !api.ValidDeploymentAttemptID(attempt) {
		http.NotFound(w, r)
		return
	}
	original := api.ProductionRolloutAttemptPath(app.Slug, attempt)
	var hash string
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		if err := r.ParseForm(); err != nil {
			api.WriteProblem(w, api.ErrValidation("reopen the saved repair promotion review"))
			return
		}
		var reviewed api.UpdateDeploymentTrafficRequest
		intent := r.PostForm.Get("intent")
		if err := json.Unmarshal([]byte(r.PostForm.Get("review")), &reviewed); err != nil ||
			reviewed.ExpectedReview == nil || reviewed.ExpectedReview.AppID != app.ID ||
			reviewed.PromotionRepair == nil || reviewed.PromotionRepair.FromPromotion != attempt ||
			intent != "check" && intent != "promote" {
			api.WriteProblem(w, api.ErrValidation("reopen the saved repair promotion review"))
			return
		}
		id := reviewed.ExpectedReview.LatestDeploymentID
		hash, err = api.DeploymentPromotionRequestHash(id, reviewed)
		if err != nil || !api.ValidDeploymentResponseCheckID(id) {
			api.WriteProblem(w, api.ErrValidation("reopen the saved repair promotion review"))
			return
		}
		if !s.verifyDashboardConfigCSRF(w, r, dashboardRepairPromotionAction(app.ID, hash, intent), dashboardRepairPromotionCookie, actor.ID) {
			return
		}
		if intent == "promote" {
			s.approveDashboardRepairPromotion(w, r, owner, id, hash[:32], original, reviewed)
			return
		}
	}

	sub, ok := s.repairSubmissionForApp(w, r, app)
	if !ok {
		return
	}
	fix, target, err := s.dashboardRepairProduction(r.Context(), sub)
	if errors.Is(err, state.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		renderProblem(w, s.log, err)
		return
	}
	data := dashboardRepairPromotionView{App: app.Slug, OriginalURL: original, Action: rolloutRepairPromotionPath(app.Slug, attempt),
		Fix: fix, Status: rolloutRepairProductionStatus(fix)}
	if rolloutRepairNeedsApproval(fix) {
		data.ApprovalURL = "/dashboard/releases/" + url.PathEscape(fix.DeploymentID) + "/approval"
	}
	if _, problem := appaccess.AuthorizeRoute(r.Clone(r.Context()), s.store, nil, actor, app, dashboardRepairPromotionPost); problem == nil {
		reviewed, ok := s.reviewDashboardRepairPromotion(r.Context(), app, fix, target)
		if ok {
			expectedHash, err := api.DeploymentPromotionRequestHash(fix.DeploymentID, reviewed)
			raw, marshalErr := json.Marshal(reviewed)
			if err == nil && marshalErr == nil {
				if r.Method == http.MethodPost && hash != expectedHash {
					api.WriteProblem(w, dashboardRepairPromotionChanged())
					return
				}
				data.Payload = string(raw)
				data.Intent = "check"
				if previewrepro.StagedFixPassed(fix.Staging, fix.Path) {
					data.Intent, data.StagedHTTP = "promote", fix.Staging.HTTPStatus
				}
				if r.Method == http.MethodPost {
					candidate, err := s.store.DeploymentByID(r.Context(), fix.DeploymentID)
					if err != nil {
						api.WriteProblem(w, dashboardRepairPromotionChanged())
						return
					}
					_, status, problem := s.promotionRepairCheck(r.Context(), app, candidate, *reviewed.PromotionRepair)
					if problem != nil {
						api.WriteProblem(w, problem)
						return
					}
					data.Intent, data.StagedHTTP = "promote", status
					data.Status = "The staged repair is ready for production review and approval."
				}
				data.CSRF, _ = s.issueDashboardFormToken(w, dashboardRepairPromotionAction(app.ID, expectedHash, data.Intent), dashboardRepairPromotionCookie, actor.ID)
			}
		}
	}
	if r.Method == http.MethodPost && data.Intent != "promote" {
		api.WriteProblem(w, dashboardRepairPromotionChanged())
		return
	}
	page := dashboard.Page{Title: "Review repair promotion", Body: "repair_promotion_review", Account: dashboardAccountView(actor, 0), Data: data}
	if err := dashboard.Render(w, s.log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, s.log, err)
	}
}

func (s *server) dashboardRepairProduction(ctx context.Context, sub repairSubmissionContext) (previewrepro.ProductionFixRelease, previewrepro.ProductionFixTarget, error) {
	var fix previewrepro.ProductionFixRelease
	var target previewrepro.ProductionFixTarget
	drafts, ok := s.store.(state.PromotionRepairDraftStore)
	if !ok {
		return fix, target, state.ErrNotFound
	}
	failed, err := s.store.DeploymentByID(ctx, sub.receipt.DeploymentID)
	if err != nil {
		return fix, target, err
	}
	repo, pinned := apihostingreceipt.PinnedPreviewRepository(api.DeploymentResponse{
		Kind: string(failed.Kind), SourceURL: failed.SourceURL, CommitSHA: failed.CommitSHA,
	})
	if !pinned || failed.AppID != sub.app.ID || failed.Scope != api.DefaultEnvScope {
		return fix, target, state.ErrNotFound
	}
	draft, err := drafts.PromotionRepairDraft(ctx, sub.receipt)
	if err != nil {
		return fix, target, err
	}
	repair := previewrepro.ProductionRepair{App: sub.app.Slug, AppID: sub.app.ID, PromotionAttemptID: sub.receipt.AttemptID,
		Path: sub.path, Repository: repo, CommitSHA: failed.CommitSHA}
	target, err = previewrepro.RegisteredPromotionFix(repair, draft)
	if err != nil {
		return fix, target, state.ErrNotFound
	}
	fix, err = s.rolloutRepairProduction(ctx, sub.app, repair, target)
	return fix, target, err
}

func (s *server) reviewDashboardRepairPromotion(ctx context.Context, app state.App, fix previewrepro.ProductionFixRelease,
	target previewrepro.ProductionFixTarget,
) (api.UpdateDeploymentTrafficRequest, bool) {
	reader, ok := s.store.(state.ReleaseReviewStore)
	if !ok || !fix.CanReview() || !api.ValidDeploymentResponseCheckID(fix.PredecessorID) {
		return api.UpdateDeploymentTrafficRequest{}, false
	}
	review, err := reader.ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
	if err != nil || len(review.ServingDeploymentIDs) != 1 || !sameReleaseEvidenceID(review.ServingDeploymentIDs[0], fix.PredecessorID) ||
		!sameReleaseEvidenceID(review.LatestDeploymentID, fix.DeploymentID) {
		return api.UpdateDeploymentTrafficRequest{}, false
	}
	selection := fix.VerificationTarget(target)
	return api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedReview: &review,
		ExpectedServingDeploymentID: &review.ServingDeploymentIDs[0], PromotionRepair: &selection}, true
}

func (s *server) approveDashboardRepairPromotion(w http.ResponseWriter, r *http.Request, owner state.Account,
	candidate, promotion, redirect string, reviewed api.UpdateDeploymentTrafficRequest,
) {
	forward := r.Clone(r.Context())
	forward.Header.Set(api.DeploymentPromotionAttemptHeader, promotion)
	forward.SetPathValue("id", candidate)
	forward.Pattern = "PATCH /v1/deployments/{id}/traffic"
	endpoint := "/v1/deployments/" + url.PathEscape(candidate) + "/traffic"
	resp := s.forwardDashboardJSON(forward, owner, http.MethodPatch, endpoint, "", "", reviewed, dashboardJSONHandler(s.requireMFA(s.updateDeploymentTraffic)))
	if resp.Code == http.StatusConflict {
		var problem api.Problem
		if json.Unmarshal(resp.Body.Bytes(), &problem) == nil && problem.Code == "deployment_promotion_attempt_accepted" {
			http.Redirect(w, r, redirect, http.StatusSeeOther)
			return
		}
	}
	if dashboardMutationSucceeded(w, resp) {
		http.Redirect(w, r, redirect, http.StatusSeeOther)
	}
}
