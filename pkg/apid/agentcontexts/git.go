package agentcontexts

// Packages that follow a branch (ADR-20261218233807 amendment 10): the
// routes that declare one. git_worker.go syncs them.

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// GitStore is the git source part of the store.
type GitStore interface {
	PutGitSource(ctx context.Context, accountID string, plan api.Plan, name string, req api.PutAgentContextGitSourceRequest) (api.AgentContextGitSource, error)
	GitSource(ctx context.Context, accountID, name string) (api.AgentContextGitSource, error)
	DeleteGitSource(ctx context.Context, accountID, name string) error
	RequestGitSync(ctx context.Context, accountID, name string) (api.AgentContextGitSource, error)
}

var _ GitStore = (*store.Store)(nil)

func (h *Handler) gitTarget(w http.ResponseWriter, r *http.Request) (GitStore, string, bool) {
	name, ok := pathName(w, r)
	if !ok {
		return nil, "", false
	}
	s, ok := h.store(w)
	if !ok {
		return nil, "", false
	}
	g, ok := s.(GitStore)
	if !ok {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Git sources are unavailable on this control-plane host")
	}
	return g, name, ok
}

func (h *Handler) failGit(w http.ResponseWriter, r *http.Request, operation string, err error) bool {
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem(w, http.StatusNotFound, "agent_context_git_source_not_found", "The package does not follow a branch")
	case errors.Is(err, store.ErrGitInstallation):
		problem(w, http.StatusConflict, "agent_context_installation_missing",
			"The account has no such GitHub installation; install the Gregale GitHub App on the repository's owner")
	default:
		return h.fail(w, r, operation, err)
	}
	return true
}

// PutGitSource answers PUT /v1/agent-context-packages/{name}/git.
func (h *Handler) PutGitSource(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.PutAgentContextGitSourceRequest
	if err := httpkit.DecodeJSONSized(r, &req, 4<<10); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"repository", "branch"?, "path"?, "installation_id"?, "live"?}`)
		return
	}
	s, name, ok := h.gitTarget(w, r)
	if !ok {
		return
	}
	req, err := agentcontext.NormalizeGitSource(req)
	if h.failGit(w, r, "set agent context git source", err) {
		return
	}
	out, err := s.PutGitSource(r.Context(), acct.ID, acct.Plan, name, req)
	if h.failGit(w, r, "set agent context git source", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetGitSource answers GET /v1/agent-context-packages/{name}/git.
func (h *Handler) GetGitSource(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.gitTarget(w, r)
	if !ok {
		return
	}
	out, err := s.GitSource(r.Context(), acct.ID, name)
	if h.failGit(w, r, "get agent context git source", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// DeleteGitSource answers DELETE /v1/agent-context-packages/{name}/git.
func (h *Handler) DeleteGitSource(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.gitTarget(w, r)
	if !ok || h.failGit(w, r, "delete agent context git source", s.DeleteGitSource(r.Context(), acct.ID, name)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// SyncGitSource answers POST /v1/agent-context-packages/{name}/git/sync.
func (h *Handler) SyncGitSource(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.gitTarget(w, r)
	if !ok {
		return
	}
	out, err := s.RequestGitSync(r.Context(), acct.ID, name)
	if h.failGit(w, r, "sync agent context git source", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusAccepted, out)
}
