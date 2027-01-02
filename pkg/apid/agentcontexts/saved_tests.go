// adr: 20261218233807
package agentcontexts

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

// TestStore is the saved tests part of the store (ADR-20261218233807
// amendment 18).
type TestStore interface {
	PutTests(ctx context.Context, accountID, name string, req api.PutAgentContextTestsRequest) (api.AgentContextTests, error)
	Tests(ctx context.Context, accountID, name string) (api.AgentContextTests, error)
	DeleteTests(ctx context.Context, accountID, name string) error
	AddTestTask(ctx context.Context, accountID, name string, task api.AgentContextSuiteTask) (api.AgentContextTests, error)
	RemoveTestTask(ctx context.Context, accountID, name, task string) (api.AgentContextTests, error)
	FailedRuns(ctx context.Context, accountID, name string) ([]api.AgentContextFailedRun, error)
	AdvanceTests(ctx context.Context, allowed func(ctx context.Context, accountID string) (bool, error), limit int) error
}

var _ TestStore = (*store.Store)(nil)

const (
	testsInterval = 5 * time.Second
	testsBatch    = 20
)

// RunTests starts the automatic tests of new proposals and stops those over
// their cost limit, until ctx ends. Every replica may run it.
func RunTests(ctx context.Context, s TestStore, allowed func(ctx context.Context, accountID string) (bool, error), log *slog.Logger) {
	ticker := time.NewTicker(testsInterval)
	defer ticker.Stop()
	for {
		if err := s.AdvanceTests(ctx, allowed, testsBatch); err != nil && ctx.Err() == nil && log != nil {
			log.WarnContext(ctx, "agent contexts: advance saved tests", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *Handler) testTarget(w http.ResponseWriter, r *http.Request) (TestStore, string, bool) {
	name, ok := pathName(w, r)
	if !ok {
		return nil, "", false
	}
	st, ok := h.store(w)
	if !ok {
		return nil, "", false
	}
	s, ok := st.(TestStore)
	if !ok {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Saved tests are unavailable on this control-plane host")
	}
	return s, name, ok
}

func (h *Handler) failTests(w http.ResponseWriter, r *http.Request, operation string, err error) bool {
	switch {
	case errors.Is(err, store.ErrNoSavedTests):
		problem(w, http.StatusConflict, "agent_context_no_saved_tests", "The package has no saved tests; save a suite that says how your agent runs first")
	case errors.Is(err, store.ErrTestTask):
		problem(w, http.StatusConflict, "agent_context_test_task_conflict", err.Error())
	default:
		return h.failSuite(w, r, operation, err)
	}
	return true
}

func (h *Handler) writeTests(w http.ResponseWriter, r *http.Request, operation string, out api.AgentContextTests, err error) {
	if !h.failTests(w, r, operation, err) {
		httpkit.WriteJSON(w, http.StatusOK, out)
	}
}

// PutTests answers PUT /v1/agent-context-packages/{name}/tests.
func (h *Handler) PutTests(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.PutAgentContextTestsRequest
	if err := httpkit.DecodeJSONSized(r, &req, 1<<20); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation,
			`The body must be {"suite": {"checkpoint", "run", "tasks", …} or {"agent", …}, "automatic"?, "max_cost_millicents"?}`)
		return
	}
	s, name, ok := h.testTarget(w, r)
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
	out, err := s.PutTests(r.Context(), acct.ID, name, req)
	h.writeTests(w, r, "save context tests", out, err)
}

// GetTests answers GET /v1/agent-context-packages/{name}/tests.
func (h *Handler) GetTests(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.testTarget(w, r)
	if !ok {
		return
	}
	out, err := s.Tests(r.Context(), acct.ID, name)
	h.writeTests(w, r, "get context tests", out, err)
}

// DeleteTests answers DELETE /v1/agent-context-packages/{name}/tests.
func (h *Handler) DeleteTests(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.testTarget(w, r)
	if !ok || h.failTests(w, r, "delete context tests", s.DeleteTests(r.Context(), acct.ID, name)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListFailedRuns answers GET /v1/agent-context-packages/{name}/tests/failures.
func (h *Handler) ListFailedRuns(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.testTarget(w, r)
	if !ok {
		return
	}
	list, err := s.FailedRuns(r.Context(), acct.ID, name)
	if !h.failTests(w, r, "list failed context runs", err) {
		httpkit.WriteJSON(w, http.StatusOK, api.AgentContextFailedRunList{Failures: list})
	}
}

// AddTestTask answers POST /v1/agent-context-packages/{name}/tests/tasks.
func (h *Handler) AddTestTask(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var task api.AgentContextSuiteTask
	if err := httpkit.DecodeJSONSized(r, &task, 64<<10); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"name", "prompt", "check"?, "from_run"?}`)
		return
	}
	s, name, ok := h.testTarget(w, r)
	if !ok {
		return
	}
	out, err := s.AddTestTask(r.Context(), acct.ID, name, task)
	h.writeTests(w, r, "add a context test", out, err)
}

// RemoveTestTask answers DELETE /v1/agent-context-packages/{name}/tests/tasks/{task}.
func (h *Handler) RemoveTestTask(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.testTarget(w, r)
	if !ok {
		return
	}
	out, err := s.RemoveTestTask(r.Context(), acct.ID, name, r.PathValue("task"))
	h.writeTests(w, r, "remove a context test", out, err)
}
