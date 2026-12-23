package agentcontexts

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// RunStore is the context-run part of the store (ADR-20261218233807 §4–5);
// *agentcontexts.Store implements it.
type RunStore interface {
	RecordRead(ctx context.Context, accountID, runKey string, ev store.ReadEvent) error
	SetOutcome(ctx context.Context, accountID, runKey string, req api.AgentContextOutcomeRequest) (api.AgentContextRun, error)
	ListRuns(ctx context.Context, accountID, before string, limit int) (api.AgentContextRunList, error)
	RunDetail(ctx context.Context, accountID, runKey string) (api.AgentContextRunDetail, error)
	Turn(ctx context.Context, accountID, runKey string, n int) (api.AgentContextTurn, error)
	DiffRuns(ctx context.Context, accountID, runKey, against string) (api.AgentContextRunDiff, error)
}

var _ RunStore = (*store.Store)(nil)

func (h *Handler) runStore(w http.ResponseWriter) (RunStore, bool) {
	s, ok := h.store(w)
	if !ok {
		return nil, false
	}
	runs, ok := s.(RunStore)
	if !ok {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Context runs are unavailable on this control-plane host")
		return nil, false
	}
	return runs, true
}

// readRunKey returns the X-Gregale-Context-Run key a read names, or "" for
// none. A malformed key answers 400, so a typo shows on the first read.
func readRunKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := strings.TrimSpace(r.Header.Get(api.AgentContextRunHeader))
	if key != "" && !agentcontext.ValidRunKey(key) {
		problem(w, http.StatusBadRequest, "agent_context_run_invalid",
			"X-Gregale-Context-Run must be 1 to 128 letters, digits or . _ : @ + = | -")
		return "", false
	}
	return key, true
}

// recordRead records a read event under the request's context run (§2). It
// never fails the read: the bytes were served, and a lost event only
// thins the timeline.
func (h *Handler) recordRead(r *http.Request, acct state.Account, key string, ev store.ReadEvent) {
	if key == "" {
		return
	}
	s, ok := h.Store.(RunStore)
	if !ok {
		return
	}
	if err := s.RecordRead(context.WithoutCancel(r.Context()), acct.ID, key, ev); err != nil {
		h.log().Warn("agent contexts: record read event", "account_id", acct.ID, "kind", ev.Kind, "err", err)
	}
}

func pathRunKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := r.PathValue("key")
	if !agentcontext.ValidRunKey(key) {
		problem(w, http.StatusNotFound, "agent_context_run_not_found", "No such context run")
		return "", false
	}
	return key, true
}

// failRun maps run-store errors; anything else goes to fail.
func (h *Handler) failRun(w http.ResponseWriter, r *http.Request, operation string, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrNotFound):
		problem(w, http.StatusNotFound, "agent_context_run_not_found", "No such context run, or it is past the plan's retention")
		return true
	case errors.Is(err, store.ErrInvalidRun):
		problem(w, http.StatusBadRequest, api.CodeValidation,
			`The outcome must be {"result": "success"|"failure"|"abandoned", "score"?: 0..1, "note"?: "..."}`)
		return true
	}
	return h.fail(w, r, operation, err)
}

// SetOutcome answers POST /v1/agent-context-runs/{key}/outcome. One
// outcome per run; a later post replaces it.
func (h *Handler) SetOutcome(w http.ResponseWriter, r *http.Request, acct state.Account) {
	key, ok := pathRunKey(w, r)
	if !ok {
		return
	}
	var req api.AgentContextOutcomeRequest
	if err := httpkit.DecodeJSONSized(r, &req, 8<<10); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"result": "success"|"failure"|"abandoned", "score"?, "note"?}`)
		return
	}
	s, ok := h.runStore(w)
	if !ok {
		return
	}
	run, err := s.SetOutcome(r.Context(), acct.ID, key, req)
	if h.failRun(w, r, "set context run outcome", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, run)
}

// ListRuns answers GET /v1/agent-context-runs?before=&limit=.
func (h *Handler) ListRuns(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limit := api.AgentContextRunsListMax
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > api.AgentContextRunsListMax {
			problem(w, http.StatusBadRequest, api.CodeValidation, "limit must be 1 to "+strconv.Itoa(api.AgentContextRunsListMax))
			return
		}
		limit = n
	}
	s, ok := h.runStore(w)
	if !ok {
		return
	}
	list, err := s.ListRuns(r.Context(), acct.ID, r.URL.Query().Get("before"), limit)
	if h.failRun(w, r, "list context runs", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, list)
}

// GetRun answers GET /v1/agent-context-runs/{key}: the run's timeline.
func (h *Handler) GetRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	key, ok := pathRunKey(w, r)
	if !ok {
		return
	}
	s, ok := h.runStore(w)
	if !ok {
		return
	}
	detail, err := s.RunDetail(r.Context(), acct.ID, key)
	if h.failRun(w, r, "get context run", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, detail)
}

// GetTurn answers GET /v1/agent-context-runs/{key}/turns/{n}.
func (h *Handler) GetTurn(w http.ResponseWriter, r *http.Request, acct state.Account) {
	key, ok := pathRunKey(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		problem(w, http.StatusBadRequest, api.CodeValidation, "The turn number must be a positive integer")
		return
	}
	s, ok := h.runStore(w)
	if !ok {
		return
	}
	turn, err := s.Turn(r.Context(), acct.ID, key, n)
	if h.failRun(w, r, "get context run turn", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, turn)
}

// DiffRuns answers GET /v1/agent-context-runs/{key}/diff?against={other}.
func (h *Handler) DiffRuns(w http.ResponseWriter, r *http.Request, acct state.Account) {
	key, ok := pathRunKey(w, r)
	if !ok {
		return
	}
	against := r.URL.Query().Get("against")
	if !agentcontext.ValidRunKey(against) {
		problem(w, http.StatusBadRequest, api.CodeValidation, "against must name another context run")
		return
	}
	s, ok := h.runStore(w)
	if !ok {
		return
	}
	diff, err := s.DiffRuns(r.Context(), acct.ID, key, against)
	if h.failRun(w, r, "diff context runs", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, diff)
}
