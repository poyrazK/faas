// adr: 20261209153953 §2, §4 — revoking a key closes the sandbox sessions it
// created; the guard pass closes dead keys' sessions and an over-budget agent
// key's; an agent key at its budget is refused a new session.
package apidserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type closedByKey struct{ key, code string }

// fakeSandboxKeys records the closes the guard asks for.
type fakeSandboxKeys struct {
	accountID string
	dead      []string
	suspended []string
	blocked   []agentstore.BlockedSandboxAccount
	capped    []agentstore.SpendCap
	// held are the accounts a pause_and_ask budget holds; cancelled, those
	// whose runs the guard cancelled.
	held, cancelled []string
	charges         []agentstore.SandboxBudgetCharge

	mu      sync.Mutex
	closed  []closedByKey
	stopped []string
	modes   []api.SandboxRunningBillingMode
	// runModes are the modes agent runs were metered under.
	runModes []api.SandboxRunningBillingMode
	egress   []api.SandboxRunningBillingMode
}

func (f *fakeSandboxKeys) FreeQuotaSuspendedAccountsWithRunningSandboxes(context.Context, int) ([]string, error) {
	return f.suspended, nil
}

func (f *fakeSandboxKeys) StopAccountSandboxesForAllowance(_ context.Context, accountID, _ string) ([]agentstore.SandboxRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, accountID)
	return []agentstore.SandboxRef{{ID: "00000000-0000-4000-8000-0000000000cc", AccountID: accountID}}, nil
}

func (f *fakeSandboxKeys) BlockedAccountsWithRunningSandboxes(context.Context, int) ([]agentstore.BlockedSandboxAccount, error) {
	return f.blocked, nil
}

func (f *fakeSandboxKeys) SpendCapReachedAccountsWithRunningSandboxes(context.Context, int) ([]agentstore.SpendCap, error) {
	return f.capped, nil
}

func (f *fakeSandboxKeys) BudgetHeldAccountsWithRunningWork(context.Context, int) ([]string, error) {
	return f.held, nil
}

func (f *fakeSandboxKeys) CancelAccountRuns(_ context.Context, accountID string, _ int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, accountID)
	return []string{"00000000-0000-4000-8000-0000000000ee"}, nil
}

func (f *fakeSandboxKeys) AccountSpendCapReached(_ context.Context, accountID string) (agentstore.SpendCap, bool, error) {
	for _, c := range f.capped {
		if c.AccountID == accountID {
			return c, true, nil
		}
	}
	return agentstore.SpendCap{}, false, nil
}

func (f *fakeSandboxKeys) StopAccountSandboxes(_ context.Context, accountID, code, message string) ([]agentstore.SandboxRef, error) {
	if message == "" {
		return nil, fmt.Errorf("no message for %s", code)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, closedByKey{"account:" + accountID, code})
	return []agentstore.SandboxRef{{ID: "00000000-0000-4000-8000-0000000000dd", AccountID: accountID}}, nil
}

func (f *fakeSandboxKeys) CloseSandboxesCreatedByKey(_ context.Context, keyID, code, _ string) ([]agentstore.SandboxRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, closedByKey{keyID, code})
	return []agentstore.SandboxRef{{ID: "00000000-0000-4000-8000-0000000000aa", AccountID: f.accountID}}, nil
}

func (f *fakeSandboxKeys) CloseAccountSandboxes(_ context.Context, accountID, code, _ string) ([]agentstore.SandboxRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, closedByKey{"account:" + accountID, code})
	return []agentstore.SandboxRef{{ID: "00000000-0000-4000-8000-0000000000bb", AccountID: accountID}}, nil
}

func (f *fakeSandboxKeys) DeadKeysWithOpenSandboxes(context.Context, int) ([]string, error) {
	return f.dead, nil
}

func (f *fakeSandboxKeys) ChargeSandboxBudgets(context.Context, int64, string, string) ([]agentstore.SandboxBudgetCharge, error) {
	return f.charges, nil
}

func (f *fakeSandboxKeys) MeterAgentRunUse(_ context.Context, mode api.SandboxRunningBillingMode, _ int) (agentstore.SandboxRunningMetered, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runModes = append(f.runModes, mode)
	return agentstore.SandboxRunningMetered{}, nil
}

func (f *fakeSandboxKeys) MeterSandboxRunningUse(_ context.Context, mode api.SandboxRunningBillingMode, _ int) (agentstore.SandboxRunningMetered, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.modes = append(f.modes, mode)
	return agentstore.SandboxRunningMetered{}, nil
}

func (f *fakeSandboxKeys) MeterSandboxEgress(_ context.Context, mode api.SandboxRunningBillingMode, _ int) (agentstore.SandboxEgressMetered, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.egress = append(f.egress, mode)
	return agentstore.SandboxEgressMetered{}, nil
}

func (f *fakeSandboxKeys) closes() []closedByKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.closed)
}

func TestSandboxKeyGuard(t *testing.T) {
	e := entityAPISetup(t)
	ctx := t.Context()
	mint := func(label string, scopes ...string) state.APIKey {
		t.Helper()
		_, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		key, err := e.store.CreateAPIKey(ctx, e.acct.ID, hash, label, scopes)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	agent := mint("agent", api.ScopeAgent, api.ScopeSandboxesWrite)
	underBudget := mint("agent-2", api.ScopeAgent, api.ScopeSandboxesWrite)
	plain := mint("ci", api.ScopeSandboxesWrite)

	t.Run("revoke closes the key's sessions", func(t *testing.T) {
		fake := &fakeSandboxKeys{accountID: e.acct.ID}
		e.s.SetSandboxKeyGuardForTest(fake)
		if r := e.do(t, http.MethodDelete, "/v1/keys/"+plain.ID, nil, nil); r.Code != http.StatusNoContent {
			t.Fatalf("revoke = %d %s", r.Code, r.Body.String())
		}
		if got := fake.closes(); !slices.Equal(got, []closedByKey{{plain.ID, apidserver.SandboxOutcomeKeyRevoked}}) {
			t.Fatalf("closes = %+v", got)
		}
	})

	t.Run("guard pass", func(t *testing.T) {
		// The agent key is at its plan default ($25 on Pro); the other is not.
		if err := e.store.AddAgentBudgetSpend(ctx, agent.ID, time.Now(), 2500*api.MillicentsPerCent); err != nil {
			t.Fatal(err)
		}
		fake := &fakeSandboxKeys{accountID: e.acct.ID, dead: []string{plain.ID}, charges: []agentstore.SandboxBudgetCharge{
			{KeyID: agent.ID, AccountID: e.acct.ID}, {KeyID: underBudget.ID, AccountID: e.acct.ID},
		}}
		e.s.SetSandboxKeyGuardForTest(fake)
		e.s.GuardSandboxKeysForTest(ctx)
		want := []closedByKey{{plain.ID, apidserver.SandboxOutcomeKeyRevoked}, {agent.ID, apidserver.SandboxOutcomeBudgetExceeded}}
		if got := fake.closes(); !slices.Equal(got, want) {
			t.Fatalf("closes = %+v, want %+v", got, want)
		}
		// Each pass meters running sessions too, off until an operator
		// sets sandbox_running_billing_mode (ADR-20261214155209 am. 1).
		if !slices.Equal(fake.modes, []api.SandboxRunningBillingMode{api.SandboxRunningBillingOff}) {
			t.Fatalf("metered under %v, want [off]", fake.modes)
		}
		// Agent runs are metered in the same pass, under the same mode
		// (amendment 3).
		if !slices.Equal(fake.runModes, fake.modes) {
			t.Fatalf("agent runs metered under %v, want %v", fake.runModes, fake.modes)
		}
		// adr: 20261214155209 — amendment 5: and the bytes their VMs sent,
		// under the same mode.
		if !slices.Equal(fake.egress, []api.SandboxRunningBillingMode{api.SandboxRunningBillingOff}) {
			t.Fatalf("egress metered under %v, want [off]", fake.egress)
		}
	})

	// adr: 20261214155209 amendment 1, decision 2 — an account suspended for
	// a used-up Free allowance has its sessions stopped by the pass.
	t.Run("guard pass stops sessions past the Free allowance", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			suspended []string
		}{
			{"no suspended account", nil},
			{"one suspended account", []string{e.acct.ID}},
		} {
			fake := &fakeSandboxKeys{accountID: e.acct.ID, suspended: tc.suspended}
			e.s.SetSandboxKeyGuardForTest(fake)
			e.s.GuardSandboxKeysForTest(ctx)
			if !slices.Equal(fake.stopped, tc.suspended) {
				t.Fatalf("%s: stopped %v, want %v", tc.name, fake.stopped, tc.suspended)
			}
			if got := fake.closes(); len(got) != 0 {
				t.Fatalf("%s: closes = %+v, want none", tc.name, got)
			}
		}
	})

	// adr: 20261224160500 — the pass stops the sessions of accounts that may
	// run nothing, each with its reason.
	t.Run("guard pass stops sessions of blocked accounts", func(t *testing.T) {
		for _, reason := range []string{agentstore.SandboxOutcomeAccountSuspended, agentstore.SandboxOutcomeAccountHeld, agentstore.SandboxOutcomeAccountDeleted} {
			fake := &fakeSandboxKeys{accountID: e.acct.ID, blocked: []agentstore.BlockedSandboxAccount{{AccountID: e.acct.ID, Reason: reason}}}
			e.s.SetSandboxKeyGuardForTest(fake)
			e.s.GuardSandboxKeysForTest(ctx)
			if got, want := fake.closes(), []closedByKey{{"account:" + e.acct.ID, reason}}; !slices.Equal(got, want) {
				t.Fatalf("%s: stopped %+v, want %+v", reason, got, want)
			}
		}
	})

	// adr: 20261214155209 — amendment 4: at the account's spend cap the pass
	// stops its sessions, and a new or resumed one is refused with the 402 a
	// refused wake answers.
	t.Run("spend cap stops sessions and refuses new ones", func(t *testing.T) {
		fake := &fakeSandboxKeys{accountID: e.acct.ID, capped: []agentstore.SpendCap{{AccountID: e.acct.ID, CapCents: 500, ObservedCents: 512}}}
		e.s.SetSandboxKeyGuardForTest(fake)
		e.s.GuardSandboxKeysForTest(ctx)
		if got, want := fake.closes(), []closedByKey{{"account:" + e.acct.ID, agentstore.SandboxOutcomeSpendCapReached}}; !slices.Equal(got, want) {
			t.Fatalf("stopped %+v, want %+v", got, want)
		}
		for name, prob := range map[string]*api.Problem{
			"new session": e.s.SandboxBudgetExhaustedForTest(ctx, e.acct, &plain),
			"resume":      e.s.SandboxSpendCapReachedForTest(ctx, e.acct),
		} {
			if prob == nil || prob.Status != http.StatusPaymentRequired || prob.Code != api.CodeAdmissionRefused {
				t.Fatalf("%s: problem = %+v, want 402 admission_refused", name, prob)
			}
			if prob.Limit == nil || *prob.Limit != 500 || prob.Observed == nil || *prob.Observed != 512 {
				t.Fatalf("%s: problem lacks the cap and the observed spend: %+v", name, prob)
			}
		}
		other := e.acct
		other.ID = "00000000-0000-4000-8000-00000000beef"
		if prob := e.s.SandboxSpendCapReachedForTest(ctx, other); prob != nil {
			t.Fatalf("an account under its cap refused: %+v", prob)
		}
		e.s.SetSandboxKeyGuardForTest(&fakeSandboxKeys{accountID: e.acct.ID})
	})

	t.Run("a budget at its limit pauses work and refuses more", func(t *testing.T) {
		fake := &fakeSandboxKeys{accountID: e.acct.ID, held: []string{e.acct.ID},
			capped: []agentstore.SpendCap{{AccountID: e.acct.ID, Budget: "everything", CapCents: 500, ObservedCents: 512}}}
		e.s.SetSandboxKeyGuardForTest(fake)
		defer e.s.SetSandboxKeyGuardForTest(&fakeSandboxKeys{accountID: e.acct.ID})
		e.s.GuardSandboxKeysForTest(ctx)
		if !slices.Contains(fake.closes(), closedByKey{"account:" + e.acct.ID, agentstore.SandboxOutcomeBudgetHeld}) || !slices.Equal(fake.cancelled, fake.held) {
			t.Fatalf("stopped %+v, cancelled the runs of %v", fake.closes(), fake.cancelled)
		}
		if prob := e.s.SandboxSpendCapReachedForTest(ctx, e.acct); prob == nil || prob.Status != http.StatusPaymentRequired || prob.Code != "financial_budget_held" {
			t.Fatalf("problem = %+v, want 402 financial_budget_held", prob)
		}
	})

	t.Run("refuses a new session at the budget", func(t *testing.T) {
		prob := e.s.SandboxBudgetExhaustedForTest(ctx, e.acct, &agent)
		if prob == nil || prob.Status != http.StatusForbidden {
			t.Fatalf("problem = %+v, want 403", prob)
		}
		raw, _ := json.Marshal(prob)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil || body["limit"] == nil {
			t.Fatalf("problem lacks its limit: %s", raw)
		}
		if prob := e.s.SandboxBudgetExhaustedForTest(ctx, e.acct, &underBudget); prob != nil {
			t.Fatalf("under budget refused: %+v", prob)
		}
		if prob := e.s.SandboxBudgetExhaustedForTest(ctx, e.acct, &plain); prob != nil {
			t.Fatalf("a non-agent key refused for budget: %+v", prob)
		}
	})
}

func TestSandboxRunningBillingModeSetting(t *testing.T) {
	for _, tc := range []struct {
		value string
		ok    bool
	}{{`"off"`, true}, {`"shadow"`, true}, {`"live"`, true}, {`"on"`, false}, {`true`, false}} {
		if err := apidserver.ValidateSandboxRunningBillingModeForTest(json.RawMessage(tc.value)); (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok %t", tc.value, err, tc.ok)
		}
	}
}
