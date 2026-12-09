package apidserver

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	dashboardPreviewResponseRoute  = "POST /dashboard/apps/{slug}/deployments/{id}/preview-response"
	dashboardPreviewResponseCookie = "faas_csrf_preview_response"
)

func (s *server) dashboardCheckPreviewResponse(w http.ResponseWriter, r *http.Request) {
	acct, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	s.renderDeploymentDetail(w, r, s.log, acct, r.PathValue("slug"), r.PathValue("id"))
}

func (s *server) dashboardPreviewResponse(w http.ResponseWriter, r *http.Request, actor state.Account, app state.App, dep state.Deployment) (*dashboard.PreviewResponseView, bool) {
	posting := r.Method == http.MethodPost
	if app.PreviewPrNumber <= 0 || app.PreviewOfSlug == "" || dep.Kind != state.DeploymentKindPreview ||
		!api.ValidPreviewAppSlug(app.Slug) || !api.ValidDeploymentResponseCheckID(dep.ID) {
		if posting {
			http.NotFound(w, r)
		}
		return nil, !posting
	}

	w.Header().Set("Cache-Control", "no-store")
	view := &dashboard.PreviewResponseView{Path: "/"}
	if api.ValidSourceConfigurationCommit(dep.CommitSHA) {
		view.DeploymentCommitSHA = dep.CommitSHA
	}
	if r.URL.Query().Has("preview_head") {
		head := api.PreviewVerificationReviewHead(r.URL.RawQuery)
		selection, err := s.loadReusedPreviewHead(r.Context(), dep, app.Slug, head, "")
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not read the selected pull request head"))
			return nil, false
		}
		if selection == nil {
			http.NotFound(w, r)
			return nil, false
		}
		view.SelectedPRHead, view.Previous = head, selection.verification
		view.Unavailable = selection.environment.Set.RootAppID == ""
	} else {
		view.Previous = state.NativePRPreviewDeploymentVerification(dep, app.Slug, s.platformHost())
		if repair := dep.PromotionRepairPreviewProof(); repair != nil && repair.App == app.PreviewOfSlug &&
			repair.Response.Matches(app.Slug, dep.CommitSHA, dep.ID) {
			view.Previous = &repair.Response
		}
		if view.Previous == nil {
			view.Previous = s.releasePreviewVerification(r.Context(), app, dep)
		}
	}
	if view.Previous != nil && api.ValidDeploymentResponseCheckPath(view.Previous.CheckedPath) {
		view.Path = view.Previous.CheckedPath
	}
	if !posting && (view.Previous != nil && view.Previous.CommitSHA == dep.CommitSHA && !view.Previous.Verified ||
		dep.Status == state.DeployFailed && (dep.ErrorCode == api.CodeBuildFailed || dep.ErrorCode == api.CodeDepInstallFailed)) {
		preview := api.AppResponse{ID: app.ID, Slug: app.Slug, PreviewOfSlug: app.PreviewOfSlug, PreviewPRNumber: app.PreviewPrNumber}
		if plan := s.dashboardPreviewReproduction(r.Context(), preview, s.deploymentResponse(r.Context(), dep, app)); plan != nil {
			view.StartRepairCommand = plan.StartRepairCommand
		}
	}
	if proof := view.Previous; !posting && proof != nil && proof.Diagnostics != nil {
		diagnostics := proof.Diagnostics
		// Dashboard views can be opened without the account's diagnostic
		// permission; independently authorize the parent before reading logs.
		if parent, owner, allowed := s.previewFailureDiagnosticsAccess(r, actor, app, diagnostics.Lookup); !allowed {
			proof.Diagnostics = nil
		} else if r.URL.Query().Get("diagnose_preview") == "1" {
			now := time.Now().UTC()
			retention := time.Duration(api.MustLimitsFor(owner.Plan).DebugTelemetryRetentionDays) * 24 * time.Hour
			if evidence, found := s.previewVerificationEvidence(r.Context(), parent, app, dep, diagnostics.Lookup, now.Add(-retention), now); found {
				view.FailureEvidence = &evidence
			} else {
				view.FailureEvidenceUnavailable = true
			}
		}
	}
	if !posting && (r.URL.Query().Has("diagnose_browser") || r.URL.Query().Has("reproduce_browser")) {
		s.dashboardBrowserFailedRequest(r, actor, app, dep, view)
	}
	if !s.dashboardPreviewReviewLink(w, r, actor, app, dep, view) {
		return nil, false
	}
	if !s.dashboardPreviewBrowser(w, r, actor, app, dep, view) {
		return nil, false
	}
	if !s.dashboardPreviewFeedback(w, r, actor, app, dep, view) {
		return nil, false
	}
	if r.Pattern == dashboardPreviewReviewRoute || r.Pattern == dashboardPreviewBrowserRoute {
		posting = false
	}

	if view.Unavailable || dep.Status != state.DeployLive || app.PreviewPrState != state.PreviewPrStateOpen || !app.AcceptsRequestInvocations() {
		if posting {
			api.WriteProblem(w, dashboardPreviewResponseUnavailable(view.SelectedPRHead))
			return nil, false
		}
		view.Unavailable = true
		return view, true
	}
	// The check can execute app code. Use the same deploy permission as the
	// native response check and recheck it before presenting private output.
	authorize := func() *api.Problem {
		_, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, app, dashboardPreviewResponseRoute)
		return problem
	}
	if problem := authorize(); problem != nil {
		if posting {
			api.WriteProblem(w, problem)
			return nil, false
		}
		return view, true
	}
	action := "preview_response_" + dep.ID
	if posting {
		r.Body = http.MaxBytesReader(w, r.Body, api.DeploymentResponseCheckMaxWireBytes)
		if !s.verifyDashboardConfigCSRF(w, r, action, dashboardPreviewResponseCookie, actor.ID) {
			return nil, false
		}
		req := api.DeploymentResponseCheckRequest{AppID: app.ID, ProjectID: app.ProjectID, Scope: api.DefaultEnvScope, Path: r.PostFormValue("path")}
		if err := req.Validate(); err != nil {
			api.WriteProblem(w, api.ErrValidation("use an app-relative GET path such as /healthz"))
			return nil, false
		}
		checkHead := func(ctx context.Context) *api.Problem {
			if view.SelectedPRHead == "" {
				return nil
			}
			env, err := s.readReusedPreviewEnvironment(ctx, dep, view.SelectedPRHead, "")
			if err != nil {
				return api.ErrCapacity("could not confirm the selected pull request head")
			}
			if env.Set.RootAppID == "" {
				return dashboardPreviewResponseUnavailable(view.SelectedPRHead)
			}
			return nil
		}
		if problem := checkHead(r.Context()); problem != nil {
			api.WriteProblem(w, problem)
			return nil, false
		}
		probe := responsecheck.Service{Store: s.store, GatewayURL: s.gatewayControlURL(r.Context())}
		result, problem := probe.Probe(r.Context(), app.Slug, dep.ID, req)
		if problem != nil {
			api.WriteProblem(w, problem)
			return nil, false
		}
		if problem := authorize(); problem != nil {
			api.WriteProblem(w, problem)
			return nil, false
		}
		if problem := checkHead(r.Context()); problem != nil {
			api.WriteProblem(w, problem)
			return nil, false
		}
		view.Path, view.Result = req.Path, &result
	}
	token, err := middleware.IssueForAuthenticatedNamed(s.sessions, action, actor.ID, dashboardPreviewResponseCookie)
	if err == nil {
		view.CSRF = token
		actionPath := "/dashboard/apps/" + app.Slug + "/deployments/" + dep.ID + "/preview-response"
		view.Action = dashboardPreviewHeadAction(actionPath, view.SelectedPRHead)
		http.SetCookie(w, &http.Cookie{Name: dashboardPreviewResponseCookie, Value: token, Path: actionPath,
			HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: int(middleware.DefaultCSRFTTL.Seconds())})
	}
	return view, true
}

func dashboardPreviewHeadAction(path, head string) string {
	if head != "" {
		return path + "?preview_head=" + head
	}
	return path
}

func dashboardPreviewResponseUnavailable(head string) *api.Problem {
	detail := "this preview deployment is no longer available for response checks"
	if head != "" {
		detail = "the preview deployment no longer serves the selected pull request head"
	}
	return api.NewProblem(http.StatusConflict, "deployment_check_target_changed", "Deployment target unavailable", detail)
}
