package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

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
			store := &fakeStore{err: &agentstore.LimitError{Limit: tc.limit, Max: 1, Observed: 2}}
			h := newHandler(store)
			h.RunContextsEnabled = func(state.Account) bool { return true }
			_, err := h.StartSuiteRun(context.Background(), state.Account{ID: "acct", Plan: api.PlanPro},
				"triage", "fix it", "suite-1234abcd-live", "run-key")
			if err == nil {
				t.Fatal("StartSuiteRun succeeded past a limit")
			}
			if got := errors.Is(err, agents.ErrSuiteRunRetry); got != tc.retry {
				t.Fatalf("retry = %v, want %v (err %v)", got, tc.retry, err)
			}
		})
	}
}

// adr: 20261224162000 — a trial measures one run, so a version that fans out
// does not for it.
func TestSuiteRunsDoNotFanOut(t *testing.T) {
	store := &fakeStore{}
	h := newHandler(store)
	h.RunContextsEnabled = func(state.Account) bool { return true }
	if _, err := h.StartSuiteRun(context.Background(), state.Account{ID: "acct", Plan: api.PlanPro}, "triage", "fix it", "suite-1234abcd-live", "run-key"); err != nil {
		t.Fatal(err)
	}
	if f := store.admission.Fanout; f == nil || f.Count != 1 {
		t.Fatalf("admitted with fan-out %+v", f)
	}
}
