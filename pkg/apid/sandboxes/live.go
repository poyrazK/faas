package sandboxes

// The browser live view (ADR-20261128180713 §1): POST …/live exposes the
// browser's live server on its guest port, privately, and answers a link
// whose preview token names the mode. The gateway tells the guest the mode;
// only a control link may take over the browser, and agent actions wait
// while a person holds it.

import (
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// OpenLive handles POST /v1/sandboxes/{id}/live.
func (h *Handler) OpenLive(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.previewsConfigured(w) {
		return
	}
	if !h.BrowserLive {
		api.WriteProblem(w, api.ErrSandboxUnsupported("live", "the browser live view is not available on this platform yet"))
		return
	}
	var body api.SandboxLiveRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	idx := acct.Plan.PlanIndex()
	if api.SandboxLiveViewersMax[idx] < 1 {
		api.WriteProblem(w, api.ErrSandboxLiveGated(acct.Plan))
		return
	}
	allowed, prob := h.allowedIPs(acct, body.AllowedIPs)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	sb, ok := h.executionSandbox(w, r, acct, "sandbox.live")
	if !ok {
		return
	}
	if !sb.Browser {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeSandboxNotBrowser, "Not a browser session",
			"the live view needs a session created with browser: true"))
		return
	}
	// The live port takes none of the plan's exposed ports (the store
	// leaves it out of the count). A session that ended or is closing is
	// ErrSandboxNotLive.
	if _, err := h.Store.ExposeSandboxPort(r.Context(), acct.ID, sb.ID, api.SandboxBrowserLivePort, api.SandboxPortPrivate, allowed,
		api.SandboxExposedPortsMax[idx]+1, false); err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.live", err))
		return
	}
	h.writeLive(w, r, acct, sb, body.Control)
}

// writeLive answers the live view link, its token good until the session
// ends at the latest.
func (h *Handler) writeLive(w http.ResponseWriter, r *http.Request, acct state.Account, sb agentstore.Sandbox, control bool) {
	mode := sandboxtoken.PreviewModeView
	if control {
		mode = sandboxtoken.PreviewModeControl
	}
	now := h.now().UTC()
	expires := now.Add(api.SandboxPreviewTokenTTLSec * time.Second)
	if sb.ExpiresAt.Before(expires) {
		expires = sb.ExpiresAt
	}
	token, err := h.Tokens.SignPreview(sandboxtoken.PreviewClaims{SandboxID: sb.ID, AccountID: sb.AccountID,
		Port: api.SandboxBrowserLivePort, IssuedAt: now, ExpiresAt: expires, Mode: mode})
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.live.token", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.live.opened", acct.ID, map[string]any{"sandbox_id": sb.ID, "mode": mode})
	}
	link := "https://" + api.SandboxPreviewHost(api.SandboxBrowserLivePort, sb.ID, h.PreviewDomain) + "/?" +
		url.Values{api.SandboxPreviewTokenParam: {token}}.Encode()
	httpkit.WriteJSON(w, http.StatusCreated, api.SandboxLive{URL: link, Mode: mode, ExpiresAt: expires})
}
