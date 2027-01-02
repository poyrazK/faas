package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

// holdAccountBudget records a pause_and_ask budget of the fixture account
// whose limit was reached: USD 5 of USD 5.
const holdAccountBudget = `
	INSERT INTO financial_budget_policies (id, account_id, revision, spec)
	SELECT 'b0000000-0000-4000-8000-000000000001', id, 1, '{"name":"everything","scope":{"kind":"account"},"currency":"USD","meters":["compute"],
	 "basis":"gross_usage","limit_millicents":500000,"notify_millicents":[],"mode":"monitored","action":"pause_and_ask","drain_seconds":0,
	 "resume_rule":"manual","enabled":true}' FROM accounts WHERE id='` + account + `';
	INSERT INTO financial_budget_stops (id, account_id, policy_id, revision, period_start, period_end, requested_at, drain_deadline, resume_rule, payload)
	SELECT 'b0000000-0000-4000-8000-000000000002', id, 'b0000000-0000-4000-8000-000000000001', 1,
	 date_trunc('month', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC',
	 (date_trunc('month', now() AT TIME ZONE 'UTC') + interval '1 month') AT TIME ZONE 'UTC',
	 now(), now(), 'manual', '{"evaluation":{"known_millicents":512000}}' FROM accounts WHERE id='` + account + `'`

// adr: 20270101150000 slice 2 — a pause_and_ask budget at its limit admits no
// run, cancels the ones that wait or run, pauses or closes sessions, and ends
// when a person changes the budget. Other actions and scopes hold nothing.
func TestBudgetHoldStopsAccountWork(t *testing.T) {
	ctx := context.Background()
	pool, s := agentdFixture(t)
	queued := admit(t, s, agents.Admission{Limits: roomy})
	session := admitSandbox(t, s, agents.SandboxAdmission{})
	if held, err := s.BudgetHeldAccountsWithRunningWork(ctx, 10); err != nil || len(held) != 0 {
		t.Fatalf("held before the limit: %v, %v", held, err)
	}
	if _, err := pool.Exec(ctx, holdAccountBudget); err != nil {
		t.Fatal(err)
	}
	_, _, err := s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", Limits: roomy})
	var refused *agents.SpendCapError
	if !errors.As(err, &refused) || refused.Budget != "everything" || refused.CapCents != 500 || refused.ObservedCents != 512 {
		t.Fatalf("admit at the budget = %v, want its refusal with 500 and 512", err)
	}
	if held, err := s.BudgetHeldAccountsWithRunningWork(ctx, 10); err != nil || len(held) != 1 || held[0] != account {
		t.Fatalf("held = %v, %v; want the account", held, err)
	}
	if refs, err := s.StopAccountSandboxes(ctx, account, agents.SandboxOutcomeBudgetHeld, "held"); err != nil || len(refs) != 1 || refs[0].ID != session.ID {
		t.Fatalf("stopped %v, %v; want the queued session", refs, err)
	}
	if runs, err := s.CancelAccountRuns(ctx, account, 10); err != nil || len(runs) != 1 || runs[0] != queued.ID {
		t.Fatalf("cancelled %v, %v; want the queued run", runs, err)
	}
	if run, err := s.Run(ctx, account, queued.ID); err != nil || run.State != agents.StateCancelled {
		t.Fatalf("run = %+v, %v; want it cancelled", run.State, err)
	}
	if held, err := s.BudgetHeldAccountsWithRunningWork(ctx, 10); err != nil || len(held) != 0 {
		t.Fatalf("nothing is left to stop, listed %v, %v", held, err)
	}
	for name, change := range map[string]string{
		"project scope": `jsonb_set(spec,'{scope}','{"kind":"project","id":"b0000000-0000-4000-8000-000000000009"}')`,
		"notify":        `jsonb_set(spec,'{action}','"notify"')`,
		"disabled":      `jsonb_set(spec,'{enabled}','false')`,
	} {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE financial_budget_policies SET spec=`+change); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if hold, held, err := s.AccountSpendCapReached(ctx, account); err != nil || held {
			t.Errorf("%s: held by %+v, %v", name, hold, err)
		}
		if _, err := pool.Exec(ctx, `UPDATE financial_budget_policies SET spec=spec || '{"scope":{"kind":"account"},"action":"pause_and_ask","enabled":true}'`); err != nil {
			t.Fatal(err)
		}
	}
	// Raising the limit is a new revision.
	if _, err := pool.Exec(ctx, `UPDATE financial_budget_policies SET revision=2`); err != nil {
		t.Fatal(err)
	}
	admit(t, s, agents.Admission{Limits: roomy})
}
