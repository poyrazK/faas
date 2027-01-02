package agents

// Agent runs for context suite trials (ADR-20261218233807 §7.3, amendment
// 8). apid's suite worker starts one run per trial with the trial's arm of the
// package and reads it until it ends; the run key is its dedupe key, so a
// worker that stops between admitting and recording a run gets the same
// run back. Trials run as release tests do (amendment 18): they deliver
// nothing and use no tool that acts.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/agenttests"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ErrSuiteRunRetry means the step could not be made now and may work later.
var ErrSuiteRunRetry = errors.New("agents: suite run step not possible now")

// SuiteAgent checks that name is an agent of the account that a suite may
// run (the agents capability is on for it). With drives, its trials also take
// an agent context.
func (h *Handler) SuiteAgent(r *http.Request, acct state.Account, name string, drives bool) *api.Problem {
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
	if drives && (h.RunContextsEnabled == nil || !h.RunContextsEnabled(acct)) {
		return api.NewProblem(http.StatusUnprocessableEntity, "agent_context_suite_agent_unavailable", "Hosted agents unavailable",
			"agent runs cannot take a context yet; give a run command")
	}
	if _, _, err := h.Store.Agent(r.Context(), acct.ID, name); err != nil {
		return h.problem(acct, "agent.get", err)
	}
	return nil
}

// SuiteTrialStore is the suite part of the store; *agentstore.Store
// implements it.
type SuiteTrialStore interface {
	SuiteAgent(ctx context.Context, accountID, name string) (version int, cases []api.AgentTest, err error)
	StartSuiteTrial(ctx context.Context, t agentstore.SuiteTrial) (run agentstore.Run, existing bool, err error)
	RunResult(ctx context.Context, accountID, runID string) (json.RawMessage, error)
}

var errNoSuiteTrials = errors.New("the agent API is unavailable on this control-plane host")

// SuiteAgentCases is the version of an agent that suites run, with its test
// cases.
func (h *Handler) SuiteAgentCases(ctx context.Context, accountID, name string) (int, []api.AgentTest, error) {
	store, ok := h.Store.(SuiteTrialStore)
	if !ok {
		return 0, nil, errNoSuiteTrials
	}
	return store.SuiteAgent(ctx, accountID, name)
}

// StartSuiteRun admits a trial's run under the account's plan limits and
// returns its ID. contextRef names the agent context of a trial with a prompt.
func (h *Handler) StartSuiteRun(ctx context.Context, acct state.Account, t agentstore.SuiteTrial, contextRef string) (string, error) {
	store, ok := h.Store.(SuiteTrialStore)
	if !ok {
		return "", errNoSuiteTrials
	}
	if h.AgentsEnabled != nil {
		if on, err := h.AgentsEnabled(ctx, acct.ID); err != nil {
			return "", fmt.Errorf("%w: read the agents capability: %w", ErrSuiteRunRetry, err)
		} else if !on {
			return "", errors.New("hosted agents are not available to this account")
		}
	}
	if t.Prompt != nil {
		admission, prob := runRequest(api.CreateAgentRunRequest{Prompt: t.Prompt, Context: contextRef, DedupeKey: t.Key})
		if prob == nil {
			prob = h.runContextProblem(acct, admission)
		}
		if prob != nil {
			return "", fmt.Errorf("%s: %s", prob.Code, prob.Detail)
		}
		t.Prompt, t.Context = admission.Prompt, admission.Context
	}
	t.AccountID, t.Limits = acct.ID, agentstore.PlanLimits(acct.Plan)
	run, existing, err := store.StartSuiteTrial(ctx, t)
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

// SuiteRunResult is how a trial's run went, as a suite trial state; empty
// while it runs. A run that succeeded also has to meet what its case expects,
// and one the agent did not end itself says nothing about it.
func (h *Handler) SuiteRunResult(ctx context.Context, accountID, runID string, expect []api.AgentTestExpect) (outcome, detail string, err error) {
	store, ok := h.Store.(SuiteTrialStore)
	if !ok {
		return "", "", errNoSuiteTrials
	}
	run, err := h.Store.Run(ctx, accountID, runID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return "", "", errors.New("the run is gone")
	}
	if err != nil {
		return "", "", fmt.Errorf("%w: read run: %w", ErrSuiteRunRetry, err)
	}
	switch {
	case !run.Terminal():
		return "", "", nil
	case run.State == agentstore.StateCancelled,
		run.State == agentstore.StateFailed && !api.AgentRunJudgesAgent(run.OutcomeCode, run.ExitCode != nil):
		return api.AgentContextSuiteTrialError, runEnd(run), nil
	case run.State != agentstore.StateSucceeded:
		return api.AgentContextSuiteTrialFailed, runEnd(run), nil
	}
	result, err := store.RunResult(ctx, accountID, runID)
	if err != nil {
		return "", "", fmt.Errorf("%w: read run result: %w", ErrSuiteRunRetry, err)
	}
	if failures := agenttests.Evaluate(expect, result); len(failures) > 0 {
		return api.AgentContextSuiteTrialFailed, strings.Join(failures, "; "), nil
	}
	return api.AgentContextSuiteTrialPassed, "", nil
}

// CancelSuiteRun asks a trial's run to stop.
func (h *Handler) CancelSuiteRun(ctx context.Context, accountID, runID string) error {
	_, err := h.Store.CancelRun(ctx, accountID, runID)
	if err == nil || errors.Is(err, agentstore.ErrNotFound) || errors.Is(err, agentstore.ErrFinished) {
		return nil
	}
	return fmt.Errorf("%w: cancel run: %w", ErrSuiteRunRetry, err)
}
