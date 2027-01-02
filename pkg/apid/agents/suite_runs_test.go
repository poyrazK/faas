package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// suiteStore is fakeStore with the suite part.
type suiteStore struct {
	*fakeStore
	trial  agentstore.SuiteTrial
	ended  agentstore.Run
	result json.RawMessage
}

func (f *suiteStore) SuiteAgent(context.Context, string, string) (int, []api.AgentTest, error) {
	return 1, nil, f.err
}

func (f *suiteStore) StartSuiteTrial(_ context.Context, t agentstore.SuiteTrial) (agentstore.Run, bool, error) {
	f.trial = t
	return agentstore.Run{ID: runID}, false, f.err
}

func (f *suiteStore) RunResult(context.Context, string, string) (json.RawMessage, error) {
	return f.result, nil
}

func (f *suiteStore) Run(context.Context, string, string) (agentstore.Run, error) {
	return f.ended, nil
}

func suiteHandler(f *suiteStore) *agents.Handler {
	h := newHandler(f.fakeStore)
	h.Store = f
	return h
}

func suiteTrial() agentstore.SuiteTrial {
	prompt := "fix it"
	return agentstore.SuiteTrial{Agent: "triage", Prompt: &prompt, Key: "run-key"}
}

// adr: 20261218233807 amendment 8 — a suite trial waits out run limits that
// clear by themselves and fails on the ones that do not.
func TestStartSuiteRunLimits(t *testing.T) {
	for _, tc := range []struct {
		limit string
		retry bool
	}{
		{"AgentRunQueuedPerAccount", true},
		{"AgentRunsPerDay", true},
		{"AgentRunRAMMBMax", false},
		{"AgentRunTimeoutMaxSec", false},
	} {
		t.Run(tc.limit, func(t *testing.T) {
			store := &suiteStore{fakeStore: &fakeStore{err: &agentstore.LimitError{Limit: tc.limit, Max: 1, Observed: 2}}}
			h := suiteHandler(store)
			h.RunContextsEnabled = func(state.Account) bool { return true }
			_, err := h.StartSuiteRun(context.Background(), state.Account{ID: "acct", Plan: api.PlanPro},
				suiteTrial(), "suite-1234abcd-live@1")
			if err == nil {
				t.Fatal("StartSuiteRun succeeded past a limit")
			}
			if got := errors.Is(err, agents.ErrSuiteRunRetry); got != tc.retry {
				t.Fatalf("retry = %v, want %v (err %v)", got, tc.retry, err)
			}
		})
	}
}

// A trial with a prompt gets its arm's context; a test case starts without
// one, so it needs no context drives.
func TestStartSuiteRunContext(t *testing.T) {
	store := &suiteStore{fakeStore: &fakeStore{}}
	h := suiteHandler(store)
	acct := state.Account{ID: "acct", Plan: api.PlanPro}
	if _, err := h.StartSuiteRun(context.Background(), acct, suiteTrial(), "suite-1234abcd-live@1"); err == nil {
		t.Fatal("a context was given while runs cannot take one")
	}
	h.RunContextsEnabled = func(state.Account) bool { return true }
	if _, err := h.StartSuiteRun(context.Background(), acct, suiteTrial(), "suite-1234abcd-live@1"); err != nil ||
		store.trial.Context == nil || store.trial.Context.Version != 1 || store.trial.AccountID != "acct" {
		t.Fatalf("trial = %+v, %v", store.trial, err)
	}
	h.RunContextsEnabled = nil
	if _, err := h.StartSuiteRun(context.Background(), acct, agentstore.SuiteTrial{Agent: "triage", Package: "shop", PackageVersion: 2, Key: "k"}, ""); err != nil ||
		store.trial.Context != nil || store.trial.PackageVersion != 2 {
		t.Fatalf("case = %+v, %v", store.trial, err)
	}
}

// Amendment 18 — a trial passes only with the answer its case expects.
func TestSuiteRunResult(t *testing.T) {
	expect := []api.AgentTestExpect{{Pointer: "/ok", Equals: json.RawMessage(`true`)}}
	exit := 1
	for name, tc := range map[string]struct {
		run    agentstore.Run
		result string
		want   string
	}{
		"running":      {agentstore.Run{State: agentstore.StateQueued}, "", ""},
		"right answer": {agentstore.Run{State: agentstore.StateSucceeded}, `{"ok":true}`, api.AgentContextSuiteTrialPassed},
		"wrong answer": {agentstore.Run{State: agentstore.StateSucceeded}, `{"ok":false}`, api.AgentContextSuiteTrialFailed},
		"agent failed": {agentstore.Run{State: agentstore.StateFailed, OutcomeCode: "invalid_result", ExitCode: &exit}, "", api.AgentContextSuiteTrialFailed},
		"no VM":        {agentstore.Run{State: agentstore.StateFailed}, "", api.AgentContextSuiteTrialError},
		"timed out":    {agentstore.Run{State: agentstore.StateTimedOut}, "", api.AgentContextSuiteTrialFailed},
		"cancelled":    {agentstore.Run{State: agentstore.StateCancelled}, "", api.AgentContextSuiteTrialError},
	} {
		h := suiteHandler(&suiteStore{fakeStore: &fakeStore{}, ended: tc.run, result: json.RawMessage(tc.result)})
		if got, detail, err := h.SuiteRunResult(context.Background(), "acct", runID, expect); err != nil || got != tc.want {
			t.Errorf("%s = %q (%s), %v; want %q", name, got, detail, err, tc.want)
		}
	}
}
