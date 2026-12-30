package agents

// Agent runs for context suite trials (ADR-20261218233807 §7.3, amendment
// 8). apid's suite worker starts one run per trial with the trial's arm
// context and reads it until it ends; the run key is its dedupe key, so a
// worker that stops between admitting and recording a run gets the same
// run back.

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ErrSuiteRunRetry means the step could not be made now and may work later.
var ErrSuiteRunRetry = errors.New("agents: suite run step not possible now")

// SuiteAgent checks that name is an agent of the account that a suite may
// run (the agents capability is on for it).
func (h *Handler) SuiteAgent(r *http.Request, acct state.Account, name string) *api.Problem {
	if h.Store == nil {
		return api.ErrCapacity("the agent API is unavailable on this control-plane host")
	}
	if h.AgentsEnabled != nil {
		on, err := h.AgentsEnabled(r.Context(), acct.ID)
		if err != nil {
			return h.problem(acct, "agent.get", err)
		}
		if !on {
			return api.NewProblem(http.StatusUnprocessableEntity, "agent_context_suite_agent_unavailable", "Hosted agents unavailable",
				"hosted agents are not available to this account; give a run command")
		}
	}
	if h.RunContextsEnabled == nil || !h.RunContextsEnabled(acct) {
		return api.NewProblem(http.StatusUnprocessableEntity, "agent_context_suite_agent_unavailable", "Hosted agents unavailable",
			"agent runs cannot take a context yet; give a run command")
	}
	if _, _, err := h.Store.Agent(r.Context(), acct.ID, name); err != nil {
		return h.problem(acct, "agent.get", err)
	}
	return nil
}

// StartSuiteRun admits a run of agent with prompt and the context ref,
// under the account's plan limits, and returns its ID.
func (h *Handler) StartSuiteRun(ctx context.Context, acct state.Account, agent, prompt, contextRef, dedupeKey string) (string, error) {
	if h.Store == nil {
		return "", errors.New("the agent API is unavailable on this control-plane host")
	}
	admission, prob := runRequest(api.CreateAgentRunRequest{Prompt: &prompt, Context: contextRef, DedupeKey: dedupeKey})
	if prob == nil {
		prob = h.runContextProblem(acct, admission)
	}
	if prob != nil {
		return "", fmt.Errorf("%s: %s", prob.Code, prob.Detail)
	}
	admission.AccountID, admission.Agent = acct.ID, agent
	admission.Limits = agentstore.PlanLimits(acct.Plan)
	// A trial measures one run, whatever the version fans out to.
	admission.Fanout = &api.AgentFanout{Count: 1}
	run, existing, err := h.Store.AdmitRun(ctx, admission)
	if err != nil {
		var limit *agentstore.LimitError
		if errors.As(err, &limit) && suiteRunLimitPasses(limit.Limit) {
			// The queue drains and the day turns over; the trial waits.
			return "", fmt.Errorf("%w: admit run: %w", ErrSuiteRunRetry, err)
		}
		if prob := h.problem(acct, "agent_run.create", err); prob.Status < http.StatusInternalServerError {
			return "", fmt.Errorf("%s: %s", prob.Code, prob.Detail)
		}
		return "", fmt.Errorf("%w: admit run: %w", ErrSuiteRunRetry, err)
	}
	if !existing && h.Audit != nil {
		h.Audit(ctx, "agent_run.created", acct.ID, map[string]any{"run_id": run.ID, "agent_id": run.AgentID,
			"version": run.AgentVersion, "trigger": "suite"})
	}
	return run.ID, nil
}

// suiteRunLimitPasses reports whether a run limit clears without the
// account changing anything: queued runs finish and the daily count resets.
func suiteRunLimitPasses(limit string) bool {
	return limit == "AgentRunQueuedPerAccount" || limit == "AgentRunsPerDay"
}

// SuiteRunState reads a trial's run: whether it has ended, and its state.
func (h *Handler) SuiteRunState(ctx context.Context, accountID, runID string) (terminal bool, runState string, err error) {
	run, err := h.Store.Run(ctx, accountID, runID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return false, "", errors.New("the run is gone")
	}
	if err != nil {
		return false, "", fmt.Errorf("%w: read run: %w", ErrSuiteRunRetry, err)
	}
	return run.Terminal(), run.State, nil
}

// CancelSuiteRun asks a trial's run to stop.
func (h *Handler) CancelSuiteRun(ctx context.Context, accountID, runID string) error {
	_, err := h.Store.CancelRun(ctx, accountID, runID)
	if err == nil || errors.Is(err, agentstore.ErrNotFound) || errors.Is(err, agentstore.ErrFinished) {
		return nil
	}
	return fmt.Errorf("%w: cancel run: %w", ErrSuiteRunRetry, err)
}
