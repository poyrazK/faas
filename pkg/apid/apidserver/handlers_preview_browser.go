package apidserver

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	dashboardPreviewBrowserRoute  = "POST /dashboard/apps/{slug}/deployments/{id}/preview-browser"
	dashboardPreviewBrowserCookie = "faas_csrf_preview_browser"
)

func (s *server) dashboardPreviewBrowser(w http.ResponseWriter, r *http.Request, actor state.Account, app state.App, dep state.Deployment, view *dashboard.PreviewResponseView) bool {
	posting := r.Pattern == dashboardPreviewBrowserRoute
	store, ok := s.store.(state.PreviewBrowserGrantStore)
	if !ok {
		if posting {
			api.WriteProblem(w, api.ErrCapacity("preview browser access is unavailable"))
		}
		return !posting
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, app, dashboardPreviewBrowserRoute); problem != nil {
		if posting {
			api.WriteProblem(w, problem)
		}
		return !posting
	}
	ctx := r.Context()
	now := time.Now().UTC()
	action := "preview_browser_" + dep.ID
	if posting {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if !s.verifyDashboardConfigCSRF(w, r, action, dashboardPreviewBrowserCookie, actor.ID) {
			return false
		}
		switch r.PostFormValue("operation") {
		case "create":
			link, problem := s.createPreviewBrowserGrant(r, store, app, dep, now)
			if problem != nil {
				api.WriteProblem(w, problem)
				return false
			}
			view.BrowserURL = link
		case "revoke":
			if err := store.RevokePreviewBrowserGrant(ctx, app.ID, dep.ID); err != nil {
				api.WriteProblem(w, api.ErrCapacity("could not revoke preview browser access"))
				return false
			}
			view.BrowserRevoked = true
		default:
			api.WriteProblem(w, api.ErrValidation("choose create or revoke"))
			return false
		}
	}
	expires, err := store.PreviewBrowserGrantExpiry(ctx, app.ID, dep.ID)
	if err == nil && expires.After(now) {
		view.BrowserExpiresAt = expires.UTC().Format("2006-01-02 15:04 UTC")
	} else if posting && err != nil && !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("could not read preview browser access"))
		return false
	}
	if previewBrowserAppEligible(app) && (app.PreviewExpiresAt == nil || app.PreviewExpiresAt.After(now)) {
		_, problem := s.previewRequestTarget(ctx, app, dep)
		view.CanShareBrowser = problem == nil
	}
	if view.CanShareBrowser || view.BrowserExpiresAt != "" {
		if token, err := middleware.IssueForAuthenticatedNamed(s.sessions, action, actor.ID, dashboardPreviewBrowserCookie); err == nil {
			view.BrowserCSRF = token
			actionPath := "/dashboard/apps/" + app.Slug + "/deployments/" + dep.ID + "/preview-browser"
			view.BrowserAction = dashboardPreviewHeadAction(actionPath, view.SelectedPRHead)
			http.SetCookie(w, &http.Cookie{Name: dashboardPreviewBrowserCookie, Value: token, Path: actionPath,
				HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: int(middleware.DefaultCSRFTTL.Seconds())})
		}
	}
	return true
}

func previewBrowserAppEligible(app state.App) bool {
	return api.NormalizeAppVisibility(app.Visibility) == api.AppVisibilityPublic &&
		previewaccess.SupportsAppGate(app.RequireAuthn, app.PublicAuthMode) && app.AppProtocol != api.AppProtocolGRPC
}

func (s *server) createPreviewBrowserGrant(r *http.Request, store state.PreviewBrowserGrantStore, app state.App, dep state.Deployment, now time.Time) (string, *api.Problem) {
	ctx := r.Context()
	if !previewBrowserAppEligible(app) {
		return "", api.NewProblem(http.StatusConflict, "preview_browser_unavailable", "Browser access unavailable", "use a protected HTTP preview with public ingress")
	}
	if _, problem := s.previewRequestTarget(ctx, app, dep); problem != nil {
		return "", problem
	}
	address, err := s.mcpReadinessPreview(ctx, app, dep)
	if err != nil {
		return "", api.ErrCapacity("could not resolve the exact deployment hostname")
	}
	link, err := url.Parse(address)
	if err != nil {
		return "", api.ErrCapacity("the deployment hostname is unavailable")
	}
	label, _, _ := strings.Cut(link.Hostname(), ".")
	if label == "" || len(label) > 63 || len(link.Hostname()) > 253 {
		return "", api.ErrCapacity("the deployment hostname is unavailable")
	}
	expires := now.Add(previewReviewLinkTTL)
	if app.PreviewExpiresAt != nil && app.PreviewExpiresAt.Before(expires) {
		expires = *app.PreviewExpiresAt
	}
	if !expires.After(now) {
		return "", previewRequestUnavailable()
	}
	token := previewaccess.NewToken()
	if err := store.PutPreviewBrowserGrant(ctx, state.PreviewBrowserGrant{AppID: app.ID, DeploymentID: dep.ID,
		TokenDigest: previewaccess.TokenDigest(token), ExpiresAt: expires}); errors.Is(err, state.ErrNotFound) {
		return "", previewRequestUnavailable()
	} else if err != nil {
		return "", api.ErrCapacity("could not create preview browser access")
	}
	link.Path, link.Fragment = previewaccess.AccessPath, token
	return link.String(), nil
}
