package agentcontexts

// Checks on pull requests that change a package (ADR-20261218233807
// amendment 11): the routes that set them up and the loop that ends them.
// git_worker.go requests them.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// CheckStore is the pull request check part of the store.
type CheckStore interface {
	GitCheckStore
	PutChecks(ctx context.Context, accountID, name string, req api.PutAgentContextChecksRequest) (api.AgentContextChecks, error)
	Checks(ctx context.Context, accountID, name string) (api.AgentContextChecks, error)
	Check(ctx context.Context, accountID, name, checkID string) (api.AgentContextCheck, error)
	DeleteChecks(ctx context.Context, accountID, name string) error
	AdvanceChecks(ctx context.Context) error
}

var _ CheckStore = (*store.Store)(nil)

// RunChecks ends checks whose suite ended or that reached their spending
// limit, until ctx ends. Every replica may run it.
func RunChecks(ctx context.Context, s CheckStore, log *slog.Logger) {
	ticker := time.NewTicker(api.AgentContextGitSyncPollSeconds * time.Second)
	defer ticker.Stop()
	for {
		if err := s.AdvanceChecks(ctx); err != nil && ctx.Err() == nil && log != nil {
			log.WarnContext(ctx, "agent contexts: advance pull request checks", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *Handler) checkTarget(w http.ResponseWriter, r *http.Request) (CheckStore, string, bool) {
	g, name, ok := h.gitTarget(w, r)
	if !ok {
		return nil, "", false
	}
	s, ok := g.(CheckStore)
	if !ok {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Pull request checks are unavailable on this control-plane host")
	}
	return s, name, ok
}

// PutChecks answers PUT /v1/agent-context-packages/{name}/git/checks.
func (h *Handler) PutChecks(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.PutAgentContextChecksRequest
	if err := httpkit.DecodeJSONSized(r, &req, 1<<20); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"suite": {"checkpoint", "run" or "agent", "tasks", …}, "max_cost_millicents"?}`)
		return
	}
	s, name, ok := h.checkTarget(w, r)
	if !ok {
		return
	}
	if p := req.Problem(); p != "" {
		problem(w, http.StatusBadRequest, api.CodeValidation, p)
		return
	}
	if p := h.suiteTargets(r, acct, req.Suite); p != nil {
		api.WriteProblem(w, p)
		return
	}
	out, err := s.PutChecks(r.Context(), acct.ID, name, req)
	if errors.Is(err, store.ErrSuiteAgent) || errors.Is(err, store.ErrNoCases) {
		h.failSuite(w, r, "set agent context checks", err)
		return
	}
	if h.failGit(w, r, "set agent context checks", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetChecks answers GET /v1/agent-context-packages/{name}/git/checks.
func (h *Handler) GetChecks(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.checkTarget(w, r)
	if !ok {
		return
	}
	out, err := s.Checks(r.Context(), acct.ID, name)
	if h.failGit(w, r, "get agent context checks", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetCheck answers GET /v1/agent-context-packages/{name}/git/checks/{id}.
func (h *Handler) GetCheck(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.checkTarget(w, r)
	if !ok {
		return
	}
	out, err := s.Check(r.Context(), acct.ID, name, r.PathValue("id"))
	if h.fail(w, r, "get agent context check", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// DeleteChecks answers DELETE /v1/agent-context-packages/{name}/git/checks.
func (h *Handler) DeleteChecks(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.checkTarget(w, r)
	if !ok || h.failGit(w, r, "delete agent context checks", s.DeleteChecks(r.Context(), acct.ID, name)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
