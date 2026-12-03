package sandboxes

// File links (ADR-20261027090013 amendment "file links"): a short-lived
// signed URL that reads or writes one workspace path of a live session,
// without the session token, for a browser, a CI job or an end user. The
// gateway streams it from the session's VM like a files call, asking apid
// where the session runs on each use (resuming a paused one), so a link
// outlives a pause and ends with its session.

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sandboxWorkspace is the guest's workspace root, which the files API is
// confined to.
const sandboxWorkspace = "/workspace"

// CreateFileLink handles POST /v1/sandboxes/{id}/file-links.
func (h *Handler) CreateFileLink(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	var body api.CreateSandboxFileLinkRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	rel, ttl, prob := fileLinkRequest(&body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	sb, err := h.Store.Sandbox(r.Context(), acct.ID, r.PathValue("id"))
	if err == nil && (agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil) {
		err = agentstore.ErrSandboxNotLive
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.file_link", err))
		return
	}
	now := h.now()
	write := body.Op == api.SandboxFileLinkWrite
	token, err := h.Tokens.SignFile(sandboxtoken.FileClaims{SandboxID: sb.ID, AccountID: sb.AccountID, Path: rel, Write: write,
		IssuedAt: now, ExpiresAt: now.Add(ttl)})
	if errors.Is(err, sandboxtoken.ErrFileTokenTooLong) {
		api.WriteProblem(w, api.ErrValidation("path has too many characters that need escaping (<, >, &, control characters) to fit in a file link; rename the file or link a shorter path"))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.file_link", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.file_link.created", sb.AccountID, map[string]any{"sandbox_id": sb.ID, "tenant_id": sb.TenantID,
			"path": rel, "op": body.Op, "expires_in_s": int(ttl.Seconds())})
	}
	route := "files:download"
	if write {
		route = "files:upload"
	}
	httpkit.WriteJSON(w, http.StatusCreated, api.SandboxFileLink{Path: rel, Op: body.Op, ExpiresAt: now.Add(ttl),
		URL: "/v1/sandboxes/" + sb.ID + "/" + route + "?" + api.SandboxFileLinkTokenParam + "=" + url.QueryEscape(token)})
}

// fileLinkRequest validates a link request, filling its defaults, and
// returns the workspace-relative path and the link's lifetime.
func fileLinkRequest(body *api.CreateSandboxFileLinkRequest) (string, time.Duration, *api.Problem) {
	if body.Op == "" {
		body.Op = api.SandboxFileLinkRead
	}
	if body.Op != api.SandboxFileLinkRead && body.Op != api.SandboxFileLinkWrite {
		return "", 0, api.ErrValidation("op must be read or write")
	}
	rel, inside := sandboxproto.WorkspacePath(sandboxWorkspace, body.Path)
	switch {
	case body.Path == "" || rel == ".":
		return "", 0, api.ErrValidation("path must name a file in the workspace")
	case !inside:
		return "", 0, api.ErrValidation("path must be inside " + sandboxWorkspace)
	case len(rel) > api.SandboxFileLinkMaxPathBytes:
		return "", 0, api.ErrValidation("path is longer than SandboxFileLinkMaxPathBytes").
			WithLimit(int64(api.SandboxFileLinkMaxPathBytes), int64(len(rel))).WithDocs(api.PlansDocsURL)
	}
	secs := body.ExpiresInSec
	if secs == 0 {
		secs = api.SandboxFileLinkDefaultSec
	}
	if secs < 1 || secs > api.SandboxFileLinkMaxSec {
		return "", 0, api.ErrValidation("expires_in_s must be 1 to SandboxFileLinkMaxSec").
			WithLimit(int64(api.SandboxFileLinkMaxSec), int64(secs)).WithDocs(api.PlansDocsURL)
	}
	return rel, time.Duration(secs) * time.Second, nil
}
