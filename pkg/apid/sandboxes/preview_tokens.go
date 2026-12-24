package sandboxes

// Preview tokens for the account's own users (ADR-20261223210000 §1): POST
// …/ports/{port}/tokens mints a private port's preview token carrying a JSON
// object, which the gateway hands the port's app in the
// Gregale-Preview-User-Data header. The app needs no login of its own to
// know who opened the preview.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// CreatePreviewToken handles POST /v1/sandboxes/{id}/ports/{port}/tokens.
func (h *Handler) CreatePreviewToken(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.previewsConfigured(w) {
		return
	}
	n, ok := pathPort(w, r)
	if !ok {
		return
	}
	var body api.CreateSandboxPreviewTokenRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	userData, ttl, prob := previewTokenInput(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	sb, ok := h.executionSandbox(w, r, acct, "sandbox.port.token")
	if !ok {
		return
	}
	if prob := h.previewTokenPort(r, acct, sb, n); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	now := h.now().UTC()
	expires := now.Add(ttl)
	if sb.ExpiresAt.Before(expires) {
		expires = sb.ExpiresAt
	}
	token, err := h.Tokens.SignPreview(sandboxtoken.PreviewClaims{SandboxID: sb.ID, AccountID: sb.AccountID, Port: n,
		IssuedAt: now, ExpiresAt: expires, UserData: userData})
	if errors.Is(err, sandboxtoken.ErrPreviewTokenTooLong) {
		api.WriteProblem(w, api.ErrValidation("user_data makes the token too long; send less of it"))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.port.token", err))
		return
	}
	if h.Audit != nil {
		// The user data is the customer's, about their own users: it stays
		// out of the audit log.
		h.Audit(r.Context(), "sandbox.port.token_created", acct.ID, map[string]any{"sandbox_id": sb.ID, "port": n,
			"user_data": userData != "", "expires_at": expires})
	}
	base := "https://" + api.SandboxPreviewHost(n, sb.ID, h.PreviewDomain)
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusCreated, api.SandboxPreviewToken{Port: n, URL: base, Token: token, ExpiresAt: expires,
		OpenURL: base + "/?" + url.Values{api.SandboxPreviewTokenParam: {token}}.Encode()})
}

func previewTokenInput(body api.CreateSandboxPreviewTokenRequest) (string, time.Duration, *api.Problem) {
	ttl := body.TTLSeconds
	if ttl == 0 {
		ttl = api.SandboxPreviewTokenTTLSec
	}
	if ttl < 1 || ttl > api.SandboxPreviewTokenTTLSec {
		return "", 0, api.ErrValidation(fmt.Sprintf("ttl_seconds must be 1-%d", api.SandboxPreviewTokenTTLSec))
	}
	userData, err := previewUserData(body.UserData)
	if err != nil {
		return "", 0, api.ErrValidation(err.Error())
	}
	return userData, time.Duration(ttl) * time.Second, nil
}

// previewTokenPort refuses a port a user's token cannot open: one not
// exposed, a public one, whose requests carry no token, the browser's live
// view, whose tokens name a mode, and any port of a session that is ending.
func (h *Handler) previewTokenPort(r *http.Request, acct state.Account, sb agentstore.Sandbox, n int) *api.Problem {
	if n == api.SandboxBrowserLivePort {
		return api.ErrValidation(fmt.Sprintf("port %d is the browser's live view; open it with POST /v1/sandboxes/{id}/live", n))
	}
	if agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil {
		return h.problem(acct, "sandbox.port.token", agentstore.ErrSandboxNotLive)
	}
	ports, err := h.Store.SandboxPorts(r.Context(), acct.ID, sb.ID)
	if err != nil {
		return h.problem(acct, "sandbox.port.token", err)
	}
	for _, p := range ports {
		if p.Port != n {
			continue
		}
		if p.Visibility != api.SandboxPortPrivate {
			return api.ErrValidation("the port is public, so its requests carry no token; expose it as private first")
		}
		return nil
	}
	return portNotFound()
}

// previewUserData is raw as compact printable ASCII, so it is a valid header
// value as it stands; empty when there is none.
func previewUserData(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", nil
	}
	if raw[0] != '{' {
		return "", errors.New("user_data must be a JSON object")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return "", errors.New("user_data must be a JSON object")
	}
	out := asciiJSON(compact.Bytes())
	if len(out) > api.SandboxPreviewUserDataMaxBytes {
		return "", fmt.Errorf("user_data is %d bytes as compact ASCII JSON; the limit is %d", len(out), api.SandboxPreviewUserDataMaxBytes)
	}
	return out, nil
}

// asciiJSON escapes every character of compact JSON a header value may not
// carry. They occur only inside strings, where \uXXXX means the same.
func asciiJSON(in []byte) string {
	out := make([]byte, 0, len(in))
	for len(in) > 0 {
		c, size := utf8.DecodeRune(in)
		in = in[size:]
		switch {
		case c < 0x7f:
			out = append(out, byte(c))
		case c > 0xffff:
			hi, lo := utf16.EncodeRune(c)
			out = fmt.Appendf(out, `\u%04x\u%04x`, hi, lo)
		default:
			out = fmt.Appendf(out, `\u%04x`, c)
		}
	}
	return string(out)
}
