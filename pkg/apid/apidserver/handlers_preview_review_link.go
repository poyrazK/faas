package apidserver

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	dashboardPreviewReviewRoute  = "POST /dashboard/apps/{slug}/deployments/{id}/preview-review-link"
	dashboardPreviewReviewCookie = "faas_csrf_preview_review_link"
	publicPreviewReviewPath      = "/v1/preview-review"
	previewReviewLinkTTL         = 30 * time.Minute
)

func (s *server) dashboardPreviewReviewLink(w http.ResponseWriter, r *http.Request, actor state.Account, app state.App, dep state.Deployment, view *dashboard.PreviewResponseView) bool {
	posting := r.Pattern == dashboardPreviewReviewRoute
	store, ok := s.store.(state.PreviewReviewLinkStore)
	if !ok {
		if posting {
			api.WriteProblem(w, api.ErrCapacity("preview review links are unavailable"))
		}
		return !posting
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, app, dashboardPreviewReviewRoute); problem != nil {
		if posting {
			api.WriteProblem(w, problem)
		}
		return !posting
	}
	ctx := r.Context()
	now := time.Now().UTC()
	action := "preview_review_link_" + dep.ID
	path := verifiedPreviewPath(view.Previous)
	if _, problem := s.previewRequestTarget(ctx, app, dep); problem != nil {
		path = ""
	}
	if posting {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if !s.verifyDashboardConfigCSRF(w, r, action, dashboardPreviewReviewCookie, actor.ID) {
			return false
		}
		switch r.PostFormValue("operation") {
		case "create":
			if path == "" {
				api.WriteProblem(w, api.NewProblem(http.StatusConflict, "preview_review_unverified", "Verified preview required", "share a serving deployment with a passing query-free GET check"))
				return false
			}
			var secret [32]byte
			_, _ = rand.Read(secret[:])
			digest := sha256.Sum256(secret[:])
			expires := now.Add(previewReviewLinkTTL)
			if app.PreviewExpiresAt != nil && app.PreviewExpiresAt.Before(expires) {
				expires = *app.PreviewExpiresAt
			}
			if !expires.After(now) {
				api.WriteProblem(w, previewRequestUnavailable())
				return false
			}
			err := store.PutPreviewReviewLink(ctx, state.PreviewReviewLink{AppID: app.ID, DeploymentID: dep.ID,
				Path: path, TokenDigest: hex.EncodeToString(digest[:]), ExpiresAt: expires})
			if errors.Is(err, state.ErrNotFound) {
				api.WriteProblem(w, previewRequestUnavailable())
				return false
			}
			if err != nil {
				api.WriteProblem(w, api.ErrCapacity("could not create the preview review link"))
				return false
			}
			link := url.URL{Scheme: "https", Host: s.platformHost(), Path: publicPreviewReviewPath, Fragment: hex.EncodeToString(secret[:])}
			view.ShareURL = link.String()
		case "revoke":
			if err := store.RevokePreviewReviewLink(ctx, app.ID, dep.ID, now); err != nil {
				api.WriteProblem(w, api.ErrCapacity("could not revoke the preview review link"))
				return false
			}
			view.ShareRevoked = true
		default:
			api.WriteProblem(w, api.ErrValidation("choose create or revoke"))
			return false
		}
	}
	link, err := store.PreviewReviewLinkByDeployment(ctx, app.ID, dep.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		if posting {
			api.WriteProblem(w, api.ErrCapacity("could not read the preview review link"))
		}
		return !posting
	}
	if err == nil && link.Active(now) {
		view.ShareExpiresAt = link.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC")
	}
	if path != "" || view.ShareExpiresAt != "" {
		view.SharePath = path
		if token, err := middleware.IssueForAuthenticatedNamed(s.sessions, action, actor.ID, dashboardPreviewReviewCookie); err == nil {
			view.ShareCSRF = token
			actionPath := "/dashboard/apps/" + app.Slug + "/deployments/" + dep.ID + "/preview-review-link"
			view.ShareAction = dashboardPreviewHeadAction(actionPath, view.SelectedPRHead)
			http.SetCookie(w, &http.Cookie{Name: dashboardPreviewReviewCookie, Value: token, Path: actionPath,
				HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: int(middleware.DefaultCSRFTTL.Seconds())})
		}
	}
	return true
}

func (s *server) redeemPreviewReviewLink(w http.ResponseWriter, r *http.Request) {
	setPreviewReviewHeaders(w)
	var input struct {
		Token string `json:"token"`
	}
	if !httpkit.DecodeJSONLimit(w, r, &input, 1024) {
		return
	}
	secret, err := hex.DecodeString(input.Token)
	if err != nil || len(secret) != 32 {
		api.WriteProblem(w, previewReviewLinkUnavailable())
		return
	}
	store, ok := s.store.(state.PreviewReviewLinkStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("preview review links are unavailable"))
		return
	}
	ctx := r.Context()
	sum := sha256.Sum256(secret)
	digest := hex.EncodeToString(sum[:])
	link, err := store.ActivePreviewReviewLink(ctx, digest, time.Now().UTC())
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, previewReviewLinkUnavailable())
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the preview review link"))
		return
	}
	app, appErr := s.store.AppByID(ctx, link.AppID)
	dep, depErr := s.store.DeploymentByID(ctx, link.DeploymentID)
	if errors.Is(appErr, state.ErrNotFound) || errors.Is(depErr, state.ErrNotFound) {
		api.WriteProblem(w, previewReviewLinkUnavailable())
		return
	}
	if appErr != nil || depErr != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the shared deployment"))
		return
	}
	if _, problem := s.previewRequestTarget(ctx, app, dep); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if !api.ValidPreviewReviewPath(link.Path) {
		api.WriteProblem(w, previewReviewLinkUnavailable())
		return
	}
	result, problem := s.probePreviewRequest(ctx, app, dep, link.Path)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// Check again before releasing the response if the owner revoked or
	// replaced the link while the application was executing.
	if _, err := store.ActivePreviewReviewLink(ctx, digest, time.Now().UTC()); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, previewReviewLinkUnavailable())
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not recheck the preview review link"))
		}
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func previewReviewLinkUnavailable() *api.Problem {
	return api.NewProblem(http.StatusNotFound, "preview_review_link_unavailable", "Preview review link unavailable", "ask the owner for a new review link")
}

func setPreviewReviewHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
}

func previewReviewPage(w http.ResponseWriter, _ *http.Request) {
	setPreviewReviewHeaders(w)
	script := sha256.Sum256([]byte(previewReviewScript))
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; connect-src 'self'; script-src 'sha256-"+base64.StdEncoding.EncodeToString(script[:])+"'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprint(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Gregale preview review</title></head>
<body><main><h1>Preview review</h1><button id="open">Load verified route</button><p id="status" role="status"></p><pre id="response"></pre></main>
<script>`, previewReviewScript, `</script></body></html>`)
}

const previewReviewScript = `
const button = document.getElementById("open");
const status = document.getElementById("status");
const output = document.getElementById("response");
button.addEventListener("click", async () => {
  button.disabled = true;
  status.textContent = "Loading preview…";
  output.textContent = "";
  try {
    const response = await fetch(location.pathname, {
      method: "POST",
      credentials: "omit",
      headers: {"Content-Type": "application/json"},
      body: JSON.stringify({token: location.hash.slice(1)})
    });
    const result = await response.json();
    if (!response.ok) {
      status.textContent = result.title || "Preview unavailable.";
      return;
    }
    status.textContent = "HTTP " + result.http_status + " · " + result.path +
      " · Commit " + result.commit_sha + " · Deployment " + result.deployment_id;
    output.textContent = result.body + (result.body_truncated ? "\n[Response truncated]" : "");
  } catch {
    status.textContent = "Preview unavailable. Try loading it again.";
  } finally {
    button.disabled = false;
  }
});
`
