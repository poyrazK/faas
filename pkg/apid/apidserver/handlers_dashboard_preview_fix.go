package apidserver

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	dashboardPreviewFixRoute  = "GET /dashboard/apps/{slug}/deployments/{id}/preview-fix"
	dashboardPublishFixRoute  = "POST /dashboard/apps/{slug}/deployments/{id}/preview-fix"
	dashboardPreviewFixCookie = "faas_csrf_preview_fix"
)

type dashboardPreviewFixData struct {
	apihostingreceipt.PreviewFixComparison
	Action    string
	CSRF      string
	Retry     bool
	BeforeURL string
	AfterURL  string
	Tracking  bool
}

func (s *server) dashboardPreviewFix(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	ctx := r.Context()
	failedIDs := r.URL.Query()["failed_deployment"]
	if len(failedIDs) != 1 || !api.ValidDeploymentResponseCheckID(failedIDs[0]) ||
		!api.ValidDeploymentResponseCheckID(r.PathValue("id")) {
		http.NotFound(w, r)
		return
	}
	owner := actor
	app, err := s.store.AppBySlug(ctx, r.PathValue("slug"))
	if err != nil || !dashboardAppOwner(r, &owner, app) {
		http.NotFound(w, r)
		return
	}
	slug, err := api.PRPreviewSlug(app.PreviewOfSlug, app.PreviewPrNumber)
	if err != nil || slug != app.Slug {
		http.NotFound(w, r)
		return
	}
	after, err := s.store.DeploymentByID(ctx, r.PathValue("id"))
	if err != nil || after.AppID != app.ID {
		http.NotFound(w, r)
		return
	}
	before, err := s.store.DeploymentByID(ctx, failedIDs[0])
	if err != nil {
		http.NotFound(w, r)
		return
	}
	comparison, err := state.ComparePRPreviewFix(app.Slug, app.ID, app.PreviewPrNumber, before, after)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	link, err := url.Parse(apihostingreceipt.PreviewFixReviewURL(s.platformHost(), app.Slug, before.ID, after.ID))
	if err != nil || link.Path == "" {
		http.NotFound(w, r)
		return
	}
	parent, err := s.store.AppBySlug(ctx, app.PreviewOfSlug)
	if err != nil || parent.PreviewOfSlug != "" || parent.Status == state.AppDeleted ||
		parent.AccountID != app.AccountID || parent.OrgID != app.OrgID || parent.ProjectID != app.ProjectID {
		http.NotFound(w, r)
		return
	}
	route := dashboardPreviewFixRoute
	if r.Method == http.MethodPost {
		route = dashboardPublishFixRoute
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, route); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	action := "preview_fix_" + before.ID + "_" + after.ID
	data := dashboardPreviewFixData{PreviewFixComparison: comparison,
		BeforeURL: api.PreviewDeploymentReviewURL(s.platformHost(), app.Slug, before.ID),
		AfterURL:  api.PreviewDeploymentReviewURL(s.platformHost(), app.Slug, after.ID)}
	reader, canRead := s.store.(state.PRPreviewEnvironmentReader)
	recorder, canRecord := s.store.(state.PRPreviewFixPublicationStore)
	canPublish := canRead && canRecord && comparison.Verified()
	var env state.PRPreviewEnvironment
	if canPublish {
		current, lookupErr := state.PRPreviewWorkloadEnvironment(ctx, reader, app.ID)
		member := current.Member(app.ID)
		stillCurrent := lookupErr == nil && member != nil && !current.Set.Closed &&
			current.Set.PRNumber == app.PreviewPrNumber && current.Set.CommitSHA == after.CommitSHA &&
			current.Set.MemberCommit(app.ID) == after.CommitSHA && after.Status == state.DeployLive &&
			member.PreviewState == state.PreviewPrStateOpen && member.DeploymentID == after.ID
		if lookupErr == nil {
			data.Publication = data.Publication.ForCurrentRelease(stillCurrent)
		}
		_, denied := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, dashboardPublishFixRoute)
		_, evidenceErr := state.ComparePRPreviewWorkloadFix(app.Slug, current.Set, before, after)
		canPublish = denied == nil && stillCurrent && current.Set.SetupError == "" && current.Set.BranchFallback == "" && evidenceErr == nil
		if canPublish {
			env = current
			_, err = s.store.GitHubInstallForAccountInstallation(ctx, owner.ID, env.Set.InstallationID)
			canPublish = err == nil
		}
	}
	if data.Publication != nil {
		data.Retry = data.Publication.Status == apihostingreceipt.PreviewFixPublicationRetry
	}
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if !s.verifyDashboardConfigCSRF(w, r, action, dashboardPreviewFixCookie, actor.ID) {
			return
		}
		if !canPublish {
			api.WriteProblem(w, previewFixUnavailable())
			return
		}
		if err := recorder.RecordPRPreviewFixPublication(ctx, owner.ID, env.Set, comparison.Recheck); err != nil {
			if errors.Is(err, state.ErrConflict) {
				api.WriteProblem(w, previewFixUnavailable())
			} else {
				api.WriteProblem(w, api.ErrCapacity("could not queue GitHub preview fix publication"))
			}
			return
		}
		s.log.InfoContext(ctx, "preview fix publication requested", "actor_account_id", actor.ID, "failed_deployment_id", before.ID, "fix_deployment_id", after.ID)
		http.Redirect(w, r, link.RequestURI(), http.StatusSeeOther)
		return
	}
	if tracks, ok := s.store.(state.PRPreviewFixTrackingStore); ok && data.Publication == nil {
		track, err := tracks.PRPreviewFixTrack(ctx, app.ID, before.ID, after.CommitSHA)
		if err == nil && track.FixDeploymentID == after.ID && track.PublicationStatus != "" {
			data.Publication = &apihostingreceipt.PreviewFixPublication{Status: previewTrackResponse(app, track).PublicationStatus}
		}
	}
	if canPublish && (data.Publication == nil || data.Retry || data.Publication.Status == api.PreviewFixPublicationUnavailable) {
		if token, err := middleware.IssueForAuthenticatedNamed(s.sessions, action, actor.ID, dashboardPreviewFixCookie); err == nil {
			data.CSRF, data.Action = token, link.RequestURI()
			http.SetCookie(w, &http.Cookie{Name: dashboardPreviewFixCookie, Value: token, Path: link.Path,
				HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: int(middleware.DefaultCSRFTTL.Seconds())})
		}
	}
	nonce := httpsec.NonceFromContext(ctx)
	if err := dashboard.Render(w, s.log, nonce, dashboard.Page{Title: "Preview fix comparison", Nonce: nonce,
		Account: dashboardAccountView(owner, 0), Body: "preview_fix", Data: data}); err != nil {
		renderProblem(w, s.log, err)
	}
}

func previewFixUnavailable() *api.Problem {
	return api.NewProblem(http.StatusConflict, "preview_fix_publish_unavailable", "Preview comparison cannot be published",
		"use a verified comparison for the current release on a connected GitHub PR, after its preview check has appeared")
}
