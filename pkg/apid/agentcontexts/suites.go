package agentcontexts

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// SuiteStore is the suite evaluation part of the store
// (ADR-20261218233807 §7.3); *agentcontexts.Store implements it.
type SuiteStore interface {
	CreateSuite(ctx context.Context, accountID, name string, req api.AgentContextSuiteRequest) (api.AgentContextSuite, error)
	ListSuites(ctx context.Context, accountID, name string) ([]api.AgentContextSuite, error)
	Suite(ctx context.Context, accountID, name, suiteID string) (api.AgentContextSuite, error)
	CancelSuite(ctx context.Context, accountID, name, suiteID string) (api.AgentContextSuite, error)
}

// SuiteSweeper removes finished suites past their retention.
type SuiteSweeper interface {
	SweepSuites(ctx context.Context, now time.Time, batch int) (int64, error)
}

var (
	_ SuiteStore   = (*store.Store)(nil)
	_ SuiteSweeper = (*store.Store)(nil)
)

// suiteStore is the store when suites can run here: the host needs the
// sandbox checkpoints a trial's session starts from.
func (h *Handler) suiteStore(w http.ResponseWriter, write bool) (SuiteStore, bool) {
	s, ok := h.store(w)
	if !ok {
		return nil, false
	}
	e, ok := s.(SuiteStore)
	if !ok || (write && h.SuiteCheckpoint == nil && h.SuiteAgent == nil) {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Context suites are unavailable on this control-plane host")
		return nil, false
	}
	return e, true
}

func (h *Handler) failSuite(w http.ResponseWriter, r *http.Request, operation string, err error) bool {
	switch {
	case errors.Is(err, store.ErrSuiteAgent):
		problem(w, http.StatusUnprocessableEntity, "agent_context_suite_agent_unavailable", "The suite's hosted agent is gone or its app has not released it")
		return true
	case errors.Is(err, store.ErrNoCases):
		problem(w, http.StatusUnprocessableEntity, "agent_context_suite_no_cases",
			"The hosted agent has no required test case; add one to its tests in gregale.yaml, or from a run with gregale agent capture, and deploy it")
		return true
	}
	if errors.Is(err, store.ErrSuitesLimit) {
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, "agent_context_suites_limit", http.StatusText(http.StatusTooManyRequests),
			"The account started as many context suites as allowed in the last 24 hours").
			WithLimit(api.AgentContextSuitesPerDay, api.AgentContextSuitesPerDay))
		return true
	}
	return h.failEvaluation(w, r, operation, err)
}

// CreateSuite answers POST /v1/agent-context-packages/{name}/suites.
func (h *Handler) CreateSuite(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	var req api.AgentContextSuiteRequest
	if err := httpkit.DecodeJSONSized(r, &req, 1<<20); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation,
			`The body must be {"version" or "proposal", "checkpoint", "run" or "agent", "tasks" (optional with "agent"), "trials"?, "timeout_seconds"?, "max_success_rate_drop"?}`)
		return
	}
	s, ok := h.suiteStore(w, true)
	if !ok {
		return
	}
	if p := req.Problem(); p != "" {
		problem(w, http.StatusBadRequest, api.CodeValidation, p)
		return
	}
	if p := h.suiteTargets(r, acct, req); p != nil {
		api.WriteProblem(w, p)
		return
	}
	suite, err := s.CreateSuite(r.Context(), acct.ID, name, req)
	if h.failSuite(w, r, "create context suite", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusAccepted, suite)
}

// suiteTargets checks that this host can run the suite, and the checkpoint or
// the hosted agent it names.
func (h *Handler) suiteTargets(r *http.Request, acct state.Account, req api.AgentContextSuiteRequest) *api.Problem {
	unavailable := func(code, detail string) *api.Problem {
		return api.NewProblem(http.StatusUnprocessableEntity, code, http.StatusText(http.StatusUnprocessableEntity), detail)
	}
	switch {
	case req.Agent != "" && h.SuiteAgent == nil:
		return unavailable("agent_context_suite_agent_unavailable", "Suites cannot run a hosted agent on this control-plane host; give a run command")
	case req.Agent == "" && h.SuiteCheckpoint == nil:
		return unavailable("agent_context_suite_checkpoints_unavailable", "Suites cannot start sandbox sessions on this control-plane host; give a hosted agent")
	}
	if req.Agent != "" {
		return h.SuiteAgent(r, acct, req.Agent, len(req.Tasks) > 0)
	}
	return h.SuiteCheckpoint(r, acct, req.Checkpoint)
}

// ListSuites answers GET /v1/agent-context-packages/{name}/suites.
func (h *Handler) ListSuites(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	s, ok := h.suiteStore(w, false)
	if !ok {
		return
	}
	list, err := s.ListSuites(r.Context(), acct.ID, name)
	if h.failSuite(w, r, "list context suites", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentContextSuiteList{Suites: list})
}

// Suite answers GET /v1/agent-context-packages/{name}/suites/{id}.
func (h *Handler) Suite(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.suite(w, r, acct, false)
}

// CancelSuite answers DELETE /v1/agent-context-packages/{name}/suites/{id}.
func (h *Handler) CancelSuite(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.suite(w, r, acct, true)
}

func (h *Handler) suite(w http.ResponseWriter, r *http.Request, acct state.Account, cancel bool) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	s, ok := h.suiteStore(w, false)
	if !ok {
		return
	}
	get, operation := s.Suite, "get context suite"
	if cancel {
		get, operation = s.CancelSuite, "cancel context suite"
	}
	suite, err := get(r.Context(), acct.ID, name, r.PathValue("id"))
	if h.failSuite(w, r, operation, err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, suite)
}
