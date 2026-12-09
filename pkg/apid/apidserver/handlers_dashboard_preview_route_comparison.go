package apidserver

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/comparisonabort"
	"github.com/onebox-faas/faas/pkg/comparisonadvance"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	dashboardPreviewRoutePublishRoute = "POST /dashboard/apps/{slug}/preview-request-comparisons/{before_request}/{after_request}"
	dashboardPreviewRouteCSRFCookie   = "faas_csrf_preview_route_comparison"
)

type dashboardPreviewRouteComparisonData struct {
	api.PreviewRouteComparison
	PublicationLabel  string
	Action            string
	CSRF              string
	Retry             bool
	CheckStaged       bool
	Publish           bool
	PromotionReview   *api.AppReleaseReview
	RollbackReady     bool
	ProductionAttempt string
	RolloutAdvance    *comparisonadvance.Review
	RolloutAbort      *comparisonabort.Review
}

func (s *server) dashboardPreviewRouteComparison(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	actor, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	comparison, problem := s.previewRouteComparisonByURL(r, actor, "https://"+s.platformHost()+r.URL.RequestURI(), nil)
	if problem != nil {
		api.WriteProblemForRequest(w, r, problem)
		return
	}
	link, err := url.Parse(comparison.ComparisonURL)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	action := "preview_route_" + comparison.Before.RequestID + "_" + comparison.After.RequestID
	store, supported := s.store.(state.PRPreviewRoutePublicationStore)
	owner, set, eligible, moved := s.previewRoutePublicationTarget(r, actor, comparison)
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if !s.verifyDashboardConfigCSRF(w, r, action, dashboardPreviewRouteCSRFCookie, actor.ID) {
			return
		}
		if r.PostFormValue("intent") == "check-staged-route" {
			_, problem := s.runStagedPreviewRoute(r, actor, api.StagedPreviewRouteRequest{
				URL: comparison.ComparisonURL, DeploymentID: r.PostFormValue("deployment_id"), Path: r.PostFormValue("path"),
			})
			if problem != nil {
				api.WriteProblemForRequest(w, r, problem)
				return
			}
			http.Redirect(w, r, link.RequestURI(), http.StatusSeeOther)
			return
		}
		if intent := r.PostFormValue("intent"); intent == "promote-staged-route" || intent == "rollback-staged-route" {
			if s.applyDashboardReviewedRoute(w, r, actor, comparison, intent) {
				http.Redirect(w, r, link.RequestURI(), http.StatusSeeOther)
			}
			return
		}
		if intent := r.PostFormValue("intent"); intent == "advance-saved-rollout" || intent == "abort-saved-rollout" {
			if s.applyDashboardSavedRollout(w, r, actor, comparison, intent) {
				http.Redirect(w, r, link.RequestURI(), http.StatusSeeOther)
			}
			return
		}
		if !supported || !eligible {
			api.WriteProblemForRequest(w, r, previewRoutePublicationUnavailable())
			return
		}
		if err := store.RecordPRPreviewRoutePublication(r.Context(), owner.ID, set, comparison); err != nil {
			if errors.Is(err, state.ErrConflict) {
				api.WriteProblemForRequest(w, r, previewRoutePublicationUnavailable())
			} else {
				api.WriteProblemForRequest(w, r, api.ErrCapacity("queue GitHub route comparison publication"))
			}
			return
		}
		s.log.InfoContext(r.Context(), "preview route publication approved", "actor_account_id", actor.ID,
			"failed_deployment_id", comparison.Before.DeploymentID, "fix_deployment_id", comparison.After.DeploymentID)
		http.Redirect(w, r, link.RequestURI(), http.StatusSeeOther)
		return
	}

	data := dashboardPreviewRouteComparisonData{PreviewRouteComparison: comparison}
	if data.Publication != nil {
		receipt := apihostingreceipt.PreviewFixPublication(*data.Publication)
		data.PublicationLabel = receipt.ForCurrentRelease(!moved).Label()
		data.Retry = receipt.Status == apihostingreceipt.PreviewFixPublicationRetry && !moved
	} else if moved {
		data.PublicationLabel = "PR moved on"
	}
	data.Publish = supported && eligible && (data.Publication == nil || data.Retry)
	if comparison.Production != nil && comparison.Production.CanCheck {
		if parent, err := s.store.AppByID(r.Context(), comparison.AppID); err == nil {
			_, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, stagedPreviewRouteAccess)
			data.CheckStaged = problem == nil
		}
	}
	data.PromotionReview, data.RollbackReady = s.dashboardReviewedRouteActions(r, actor, comparison)
	if data.PromotionReview != nil || data.RollbackReady {
		data.ProductionAttempt, _ = api.NewDeploymentPromotionAttemptID()
	}
	data.RolloutAdvance, data.RolloutAbort = s.dashboardSavedRolloutControls(r, actor, comparison)
	if data.Publish || data.CheckStaged || data.ProductionAttempt != "" || data.RolloutAdvance != nil || data.RolloutAbort != nil {
		if token, err := middleware.IssueForAuthenticatedNamed(s.sessions, action, actor.ID, dashboardPreviewRouteCSRFCookie); err == nil {
			data.CSRF, data.Action = token, link.RequestURI()
			http.SetCookie(w, &http.Cookie{Name: dashboardPreviewRouteCSRFCookie, Value: token, Path: link.Path,
				HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: int(middleware.DefaultCSRFTTL.Seconds())})
		}
	}
	page := dashboard.Page{Title: "Preview request comparison", Body: "preview_route_comparison",
		Account: dashboardAccountView(actor, 0), Data: data}
	if err := dashboard.Render(w, s.log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, s.log, err)
	}
}

func (s *server) previewRoutePublicationTarget(r *http.Request, actor state.Account, comparison api.PreviewRouteComparison) (state.Account, state.PRPreviewSet, bool, bool) {
	if !comparison.Recovered {
		return state.Account{}, state.PRPreviewSet{}, false, false
	}
	ctx := r.Context()
	parent, err := s.store.AppByID(ctx, comparison.AppID)
	if err != nil {
		return state.Account{}, state.PRPreviewSet{}, false, false
	}
	owner, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, dashboardPreviewRoutePublishRoute)
	if problem != nil {
		return state.Account{}, state.PRPreviewSet{}, false, false
	}
	if comparison.WorkloadAppID != parent.ID {
		workload, err := s.store.AppByID(ctx, comparison.WorkloadAppID)
		if err != nil {
			return owner, state.PRPreviewSet{}, false, false
		}
		if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, workload, dashboardPreviewRoutePublishRoute); problem != nil {
			return owner, state.PRPreviewSet{}, false, false
		}
	}
	reader, ok := s.store.(state.PRPreviewEnvironmentReader)
	after, err := s.store.DeploymentByID(ctx, comparison.After.DeploymentID)
	if !ok || err != nil {
		return owner, state.PRPreviewSet{}, false, false
	}
	env, err := state.PRPreviewWorkloadEnvironment(ctx, reader, after.AppID)
	member := env.Member(after.AppID)
	if err != nil {
		return owner, state.PRPreviewSet{}, false, errors.Is(err, state.ErrNotFound) || after.Status != state.DeployLive
	}
	if after.Status != state.DeployLive || env.Set.Closed || env.Set.CommitSHA != after.CommitSHA || env.Set.MemberCommit(after.AppID) != after.CommitSHA ||
		member == nil || member.DeploymentID != after.ID || member.PreviewState != state.PreviewPrStateOpen {
		return owner, env.Set, false, true
	}
	if env.Set.SetupError != "" || env.Set.BranchFallback != "" {
		return owner, env.Set, false, false
	}
	_, err = s.store.GitHubInstallForAccountInstallation(ctx, owner.ID, env.Set.InstallationID)
	return owner, env.Set, err == nil, false
}

func previewRoutePublicationUnavailable() *api.Problem {
	return api.NewProblem(http.StatusConflict, "preview_route_publication_unavailable", "Route comparison cannot be published",
		"use a recovered route comparison for the exact current GitHub preview after its check has appeared")
}

// dashboardReviewedRouteActions resolves the live traffic shown to the signer
// of either form. The normal API handlers still enforce their write guards.
func (s *server) dashboardReviewedRouteActions(r *http.Request, actor state.Account, comparison api.PreviewRouteComparison) (*api.AppReleaseReview, bool) {
	production := comparison.Production
	if production == nil {
		return nil, false
	}
	reader, ok := s.store.(state.ReleaseReviewStore)
	if !ok {
		return nil, false
	}
	parent, err := s.store.AppByID(r.Context(), comparison.AppID)
	if err != nil {
		return nil, false
	}
	review, err := reader.ReadReleaseReview(r.Context(), parent.ID, api.DefaultEnvScope)
	if err != nil || len(review.ServingDeploymentIDs) != 1 {
		return nil, false
	}
	if production.PromotionReviewURL != "" && production.Promotion == nil {
		_, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, "PATCH /v1/deployments/{id}/traffic")
		if problem == nil && sameReleaseEvidenceID(review.LatestDeploymentID, production.DeploymentID) {
			return &review, false
		}
	}
	if production.Promotion != nil && production.Promotion.RollbackVerificationPath() != "" && production.Rollback == nil &&
		sameReleaseEvidenceID(review.ServingDeploymentIDs[0], production.DeploymentID) {
		_, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, "POST /v1/apps/{slug}/rollback")
		return nil, problem == nil
	}
	return nil, false
}

func (s *server) applyDashboardReviewedRoute(w http.ResponseWriter, r *http.Request, actor state.Account, comparison api.PreviewRouteComparison, intent string) bool {
	attempt := r.PostFormValue("attempt_id")
	if !api.ValidDeploymentAttemptID(attempt) || comparison.Production == nil {
		api.WriteProblemForRequest(w, r, api.ErrValidation("reopen the saved production review"))
		return false
	}
	production := comparison.Production
	parent, err := s.store.AppByID(r.Context(), comparison.AppID)
	if err != nil {
		api.WriteProblemForRequest(w, r, stagedPreviewRouteProblem("The original production app is unavailable."))
		return false
	}
	action, method := "PATCH /v1/deployments/{id}/traffic", http.MethodPatch
	endpoint, header := "/v1/deployments/"+url.PathEscape(production.DeploymentID)+"/traffic", api.DeploymentPromotionAttemptHeader
	handle := s.updateDeploymentTraffic
	if intent == "rollback-staged-route" {
		action, method = "POST /v1/apps/{slug}/rollback", http.MethodPost
		endpoint, header = "/v1/apps/"+url.PathEscape(parent.Slug)+"/rollback", api.RollbackAttemptHeader
		handle = s.rollbackApp
	}
	owner, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, action)
	if problem != nil {
		api.WriteProblemForRequest(w, r, problem)
		return false
	}
	review, canRollback := s.dashboardReviewedRouteActions(r, actor, comparison)
	var body any
	if intent == "promote-staged-route" {
		if production.Promotion != nil && production.Promotion.AttemptID == attempt {
			return true
		}
		selection, err := comparison.StagedPromotion(r.PostFormValue("path"))
		if err != nil || review == nil || selection.CheckID != r.PostFormValue("check_id") ||
			production.DeploymentID != r.PostFormValue("deployment_id") || review.ConfigurationHash != r.PostFormValue("configuration_hash") ||
			!sameReleaseEvidenceID(review.ServingDeploymentIDs[0], r.PostFormValue("predecessor_id")) {
			api.WriteProblemForRequest(w, r, stagedPreviewRouteProblem("The route check or production review changed. Reopen the comparison and review production again."))
			return false
		}
		selection.Rollout = r.PostFormValue("rollout")
		body = api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedReview: review,
			ExpectedServingDeploymentID: &review.ServingDeploymentIDs[0], StagedPreviewRoute: &selection}
	} else {
		if production.Rollback != nil && sameReleaseEvidenceID(production.Rollback.ID, attempt) {
			return true
		}
		promotion := production.Promotion
		if !canRollback || promotion == nil || promotion.AttemptID != r.PostFormValue("promotion_attempt_id") ||
			promotion.ExpectedServingDeploymentID != r.PostFormValue("predecessor_id") {
			api.WriteProblemForRequest(w, r, stagedPreviewRouteProblem("The rollback review changed. Reopen the comparison and review the serving releases."))
			return false
		}
		body = api.RollbackRequest{TargetDeploymentID: &promotion.ExpectedServingDeploymentID,
			ExpectedCurrentDeploymentID: &promotion.DeploymentID, PromotionAttemptID: promotion.AttemptID,
			Reason: "Restore the predecessor after the saved route failed on production."}
	}
	forward := r.Clone(r.Context())
	forward.Header.Set(header, attempt)
	forward.SetPathValue("id", production.DeploymentID)
	return dashboardMutationSucceeded(w, s.forwardDashboardJSON(forward, owner, method, endpoint, "", "", body, dashboardJSONHandler(s.requireMFA(handle))))
}

const (
	savedRolloutAdvanceRoute = "POST /v1/deployments/{id}/canary/advance"
	savedRolloutAbortRoute   = "POST /v1/apps/{slug}/rollouts/recover"
)

func (s *server) dashboardSavedRolloutControls(r *http.Request, actor state.Account, c api.PreviewRouteComparison) (*comparisonadvance.Review, *comparisonabort.Review) {
	source := comparisonabort.SavedPreview(c, c.Before.App, c.AppID)
	if source == nil {
		return nil, nil
	}
	parent, err := s.store.AppByID(r.Context(), c.AppID)
	if err != nil {
		return nil, nil
	}
	checkID := c.Production.CheckID
	var advance *comparisonadvance.Review
	var abort *comparisonabort.Review
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, savedRolloutAdvanceRoute); problem == nil {
		if review, err := comparisonadvance.SelectRollout(source, checkID, comparisonadvance.DefaultReason, -1); err == nil {
			advance = &review
		}
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, savedRolloutAbortRoute); problem == nil {
		if review, err := comparisonabort.SelectRollout(source, checkID, comparisonabort.DefaultReason); err == nil {
			abort = &review
		}
	}
	return advance, abort
}

func (s *server) applyDashboardSavedRollout(w http.ResponseWriter, r *http.Request, actor state.Account, c api.PreviewRouteComparison, intent string) bool {
	view := comparisonabort.SavedPreview(c, c.Before.App, c.AppID)
	step, err := strconv.Atoi(r.PostFormValue("step"))
	if view == nil || err != nil || step != view.Rollout.Step || r.PostFormValue("attempt_id") != view.PromotionAttemptID ||
		r.PostFormValue("check_id") != c.Production.CheckID {
		api.WriteProblemForRequest(w, r, api.ComparisonCanaryAdvanceChanged())
		return false
	}
	parent, err := s.store.AppByID(r.Context(), c.AppID)
	if err != nil {
		api.WriteProblemForRequest(w, r, api.ComparisonCanaryAdvanceChanged())
		return false
	}
	advance, abort := s.dashboardSavedRolloutControls(r, actor, c)
	action, endpoint, handle := savedRolloutAdvanceRoute, "/v1/deployments/"+url.PathEscape(view.DeploymentID)+"/canary/advance", s.advanceCanary
	var body any
	if intent == "advance-saved-rollout" && advance != nil {
		body = api.AdvanceCanaryRequest{ExpectedStep: advance.Guard.Step, ComparisonAdvance: &advance.Guard}
	} else if intent == "abort-saved-rollout" && abort != nil {
		action, endpoint, handle = savedRolloutAbortRoute, "/v1/apps/"+url.PathEscape(parent.Slug)+"/rollouts/recover", s.recoverRollout
		body = abort.Request
	}
	if body == nil {
		api.WriteProblemForRequest(w, r, api.ComparisonCanaryAdvanceChanged())
		return false
	}
	owner, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, action)
	if problem != nil {
		api.WriteProblemForRequest(w, r, problem)
		return false
	}
	forward := r.Clone(r.Context())
	forward.SetPathValue("id", view.DeploymentID)
	return dashboardMutationSucceeded(w, s.forwardDashboardJSON(forward, owner, http.MethodPost, endpoint, "", "", body, dashboardJSONHandler(s.requireMFA(handle))))
}
