package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

type PreviewBrowserGrantAuthorizer func(context.Context, string, string, string, time.Time) (time.Time, error)

func (h *Handler) WithPreviewBrowserAccess(authorize PreviewBrowserGrantAuthorizer) *Handler {
	h.previewBrowserAuthorize = authorize
	return h
}

// Keep the platform cookie out of policy header snapshots and guest traffic.
// Even a malformed or duplicate cookie is removed before forwarding.
func takePreviewBrowserCookie(r *http.Request) (string, bool) {
	return takePlatformCookie(r, previewaccess.CookieName)
}

func takePlatformCookie(r *http.Request, cookie string) (string, bool) {
	if !strings.Contains(r.Header.Get("Cookie"), cookie) {
		if len(r.Header.Values("Cookie")) <= 1 {
			return "", false
		}
	}
	var kept []string
	var value string
	count := 0
	for _, line := range r.Header.Values("Cookie") {
		for _, part := range strings.Split(line, ";") {
			part = strings.TrimSpace(part)
			name, v, _ := strings.Cut(part, "=")
			if strings.TrimSpace(name) == cookie {
				value = strings.TrimSpace(v)
				count++
			} else if part != "" {
				kept = append(kept, part)
			}
		}
	}
	if count == 0 {
		return "", false
	}
	r.Header.Del("Cookie")
	if len(kept) != 0 {
		r.Header.Set("Cookie", strings.Join(kept, "; "))
	}
	if count != 1 {
		value = ""
	}
	return value, true
}

func isPreviewBrowserSetCookie(name, value string) bool {
	if !strings.EqualFold(name, "Set-Cookie") {
		return false
	}
	cookie, _, _ := strings.Cut(strings.TrimSpace(value), "=")
	cookie = strings.TrimSpace(cookie)
	return cookie == previewaccess.CookieName || cookie == previewaccess.CommentCookieName
}

func previewBrowserHost(r *http.Request, app App) bool {
	_, slug, ok := hostidentity.DeploymentScopeFromHost(hostidentity.DeploySuffix(), hostname(r.Host))
	return ok && slug == app.Slug && app.PinnedDeploymentID != "" &&
		api.NormalizeAppVisibility(app.Visibility) == api.AppVisibilityPublic && app.AppProtocol != api.AppProtocolGRPC &&
		(previewaccess.SupportsAppGate(app.RequireAuthn, app.PublicAuth.Mode) || !app.IsPreview && app.PublicAuth.Mode == api.AppPublicAuthModeOpen)
}

func (h *Handler) checkPreviewBrowserGrant(w http.ResponseWriter, r *http.Request, app App, digest string) (time.Time, bool) {
	if digest == "" || !previewBrowserHost(r, app) {
		api.WriteProblem(w, previewBrowserDenied())
		return time.Time{}, false
	}
	if h.previewBrowserAuthorize == nil {
		api.WriteProblem(w, api.ErrCapacity("preview browser access is unavailable"))
		return time.Time{}, false
	}
	expires, err := h.previewBrowserAuthorize(r.Context(), app.ID, app.PinnedDeploymentID, digest, time.Now().UTC())
	if errors.Is(err, state.ErrNotFound) && h.previewComments != nil {
		// A comment link opens the preview too (ADR-20270101170000).
		var link state.PreviewCommentLink
		link, err = h.previewComments.AuthorizePreviewCommentLink(r.Context(), app.ID, app.PinnedDeploymentID, digest, time.Now().UTC())
		expires = link.ExpiresAt
	}
	if errors.Is(err, state.ErrNotFound) || err == nil && !expires.After(time.Now()) {
		api.WriteProblem(w, previewBrowserDenied())
		return time.Time{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not check preview browser access"))
		return time.Time{}, false
	}
	return expires, true
}

func previewBrowserDenied() *api.Problem {
	return api.NewProblem(http.StatusForbidden, "preview_browser_access_denied", "Preview browser access unavailable",
		"ask the app administrator for a browser link to this deployment")
}

func setPreviewBrowserHeaders(h http.Header) {
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", previewRobotsTag)
	markSharedCachePrivate(h)
}

func (h *Handler) redeemPreviewBrowserAccess(w http.ResponseWriter, r *http.Request, app App) {
	if h.previewBrowserAuthorize == nil || !previewBrowserHost(r, app) {
		api.WriteProblem(w, previewBrowserDenied())
		return
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		digest := sha256.Sum256([]byte(previewBrowserScript))
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'sha256-"+base64.StdEncoding.EncodeToString(digest[:])+"'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, previewBrowserPage)
		}
		return
	}
	if r.Method != http.MethodPost || r.URL.RawQuery != "" {
		api.WriteProblem(w, previewBrowserDenied())
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "https://"+r.Host {
		api.WriteProblem(w, previewBrowserDenied())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	var body struct {
		Token string `json:"token"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF {
		api.WriteProblem(w, previewBrowserDenied())
		return
	}
	expires, ok := h.checkPreviewBrowserGrant(w, r, app, previewaccess.TokenDigest(body.Token))
	if !ok {
		return
	}
	http.SetCookie(w, &http.Cookie{Name: previewaccess.CookieName, Value: body.Token, Path: "/", Expires: expires,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	w.WriteHeader(http.StatusNoContent)
}

const previewBrowserPage = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Open private preview</title>
<main><h1>Open private preview</h1><button type="button" id="open">Open preview</button><p id="status" role="status"></p></main>
<script>` + previewBrowserScript + `</script></html>`

const previewBrowserScript = `
const token = location.hash.slice(1);
history.replaceState(null, "", location.pathname);
const button = document.getElementById("open");
const status = document.getElementById("status");
button.addEventListener("click", async () => {
  button.disabled = true;
  try {
    const response = await fetch(location.pathname, {
      method: "POST",
      headers: {"Content-Type": "application/json"},
      body: JSON.stringify({ token })
    });
    if (response.ok) {
      location.replace("/");
      return;
    }
  } catch {}
  status.textContent = "Browser access is unavailable. Ask for a new link.";
  button.disabled = false;
});
`

type previewBrowserDeploymentContextKey struct{}

func stampPreviewBrowserResponse(ctx context.Context, headers http.Header) {
	if deployment, ok := ctx.Value(previewBrowserDeploymentContextKey{}).(string); ok {
		headers.Set(api.DeploymentIDHeader, deployment)
	}
}

// PreviewBrowserFailureRecorder records a pointer to a failed request while
// the browser grant is active. The request journal remains the source of logs.
type PreviewBrowserFailureRecorder func(context.Context, string, string, string, api.PreviewRequestURLLookup, int) error

func (h *Handler) WithPreviewBrowserFailureRecorder(record PreviewBrowserFailureRecorder) *Handler {
	h.previewBrowserRecordFailure = record
	return h
}

func (h *Handler) browserFailureCapture(ctx context.Context, r *http.Request, app App, deploymentID, digest string) func(int) {
	if h.previewBrowserRecordFailure == nil || !app.IsPreview || r.Method != http.MethodGet ||
		!api.MustLimitsFor(app.Plan).DebugTelemetryEnabled {
		return nil
	}
	requestID, _ := ctx.Value(previewTelemetryRequestIDKey{}).(string)
	lookup := api.PreviewRequestURLLookup{URL: "https://" + hostname(r.Host), RequestID: requestID}
	if _, err := lookup.Host(); err != nil {
		return nil
	}
	return func(status int) {
		// Bound the wait and let the original response finish on a storage
		// error. Record before sending headers so CI can complete immediately.
		ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		if err := h.previewBrowserRecordFailure(ctx, app.ID, deploymentID, digest, lookup, status); err != nil && h.log != nil {
			h.log.Debug("preview browser request evidence unavailable", "request_id", requestID, "err", err)
		}
	}
}
