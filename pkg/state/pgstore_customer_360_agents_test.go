package state_test

// adr: 20261222164500 — Customer 360 reads a tenant's finished agent runs per
// agent inside the window, and every tenant's totals for the ranked list.

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgCustomer360AgentRuns(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, _ := seedPgAccountAndApp(t, s, ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	tenant, other := uuid.NewString(), uuid.NewString()
	for i, id := range []string{tenant, other} {
		exec(`INSERT INTO platform_tenants (id, account_id, external_ref, name) VALUES ($1, $2, $3, $3)`, id, account.ID, []string{"acme", "beta"}[i])
	}
	triage, report := uuid.NewString(), uuid.NewString()
	for id, name := range map[string]string{triage: "triage", report: "report"} {
		exec(`INSERT INTO agents (id, account_id, name, latest_version) VALUES ($1, $2, $3, 1)`, id, account.ID, name)
		exec(`INSERT INTO agent_versions (agent_id, version, account_id, harness_preset, prompt_template, timeout_sec)
			VALUES ($1, 1, $2, 'codex', 'go', 60)`, id, account.ID)
	}
	end := time.Now().UTC().Truncate(time.Hour)
	start := end.Add(-3 * time.Hour)
	for _, r := range []struct {
		tenant any
		agent  string
		state  string
		at     time.Time
		cost   int64
	}{
		{tenant, triage, "succeeded", start, 100},
		{tenant, triage, "failed", start.Add(time.Minute), 40},
		{tenant, triage, "cancelled", start.Add(time.Minute), 0}, // never called a model
		{tenant, report, "succeeded", start, 900},
		{tenant, triage, "succeeded", start.Add(-time.Second), 9999}, // before the window
		{tenant, triage, "succeeded", end, 9999},                     // the window's end is exclusive
		{other, triage, "timed_out", start, 7},
		{nil, triage, "succeeded", start, 9999}, // the seller's own run
	} {
		id := uuid.NewString()
		exec(`INSERT INTO agent_runs (id, account_id, agent_id, agent_version, tenant_id, trigger, state, timeout_sec, finished_at)
			VALUES ($1, $2, $3, 1, $4, 'api', $5, 60, $6)`, id, account.ID, r.agent, r.tenant, r.state, r.at)
		if r.cost == 0 {
			continue
		}
		exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents, calls) VALUES ($1, $2, $3, 2)`, id, account.ID, r.cost)
		exec(`INSERT INTO agent_run_usage (run_id, account_id, method, samples, expected_samples, measured_ms, paused_ms,
			private_mb_ms, unpaused_private_mb_ms, billable_mb_ms, peak_private_mb, cold_boot)
			VALUES ($1, $2, 1, 1, 1, 10, 0, 50, 50, 50, 5, false)`, id, account.ID)
	}
	runs, err := s.Customer360TenantAgentRuns(ctx, account.ID, tenant, start, end)
	want := []state.Customer360AgentRuns{
		{AgentID: report, AgentName: "report", Runs: 1, Succeeded: 1, ModelCalls: 2, AICostMillicents: 900, BillableMBMS: 50},
		{AgentID: triage, AgentName: "triage", Runs: 3, Succeeded: 1, Cancelled: 1, ModelCalls: 4, AICostMillicents: 140,
			UnsuccessfulAICostMillicents: 40, BillableMBMS: 100},
	}
	if err != nil || len(runs) != len(want) || runs[0] != want[0] || runs[1] != want[1] {
		t.Fatalf("tenant agent runs = %+v, %v", runs, err)
	}
	totals, err := s.Customer360AccountAgentRuns(ctx, account.ID, start, end)
	if err != nil || len(totals) != 2 || totals[tenant] != (state.Customer360AgentTotals{Runs: 4, AICostMillicents: 1040, BillableMBMS: 150}) ||
		totals[other] != (state.Customer360AgentTotals{Runs: 1, AICostMillicents: 7, BillableMBMS: 50}) {
		t.Fatalf("account agent runs = %+v, %v", totals, err)
	}
	// adr: 20261222164500 — a run on the customer's own key costs the
	// seller nothing, so it counts as a run without model cost.
	exec(`INSERT INTO agent_offers (agent_id, account_id) VALUES ($1, $2)`, report, account.ID)
	exec(`INSERT INTO agent_offer_revisions (agent_id, revision, title, pricing_model, price_millicents, model_key) VALUES ($1, 1, 'R', 'per_run', 1, 'customer')`, report)
	exec(`UPDATE agent_runs SET offer_revision = 1 WHERE agent_id = $1`, report)
	runs, err = s.Customer360TenantAgentRuns(ctx, account.ID, tenant, start, end)
	if err != nil || len(runs) != 2 || runs[1].AgentID != report || runs[1].Runs != 1 || runs[1].ModelCalls != 2 || runs[1].AICostMillicents != 0 {
		t.Fatalf("customer key runs = %+v, %v", runs, err)
	}
	totals, err = s.Customer360AccountAgentRuns(ctx, account.ID, start, end)
	if err != nil || totals[tenant] != (state.Customer360AgentTotals{Runs: 4, AICostMillicents: 140, BillableMBMS: 150}) {
		t.Fatalf("account totals with customer keys = %+v, %v", totals, err)
	}
	// adr: 20261224162000 — a fan-out is one run at its members' cost.
	parent := uuid.NewString()
	for i, id := range []string{parent, uuid.NewString(), uuid.NewString()} {
		exec(`INSERT INTO agent_runs (id, account_id, agent_id, agent_version, tenant_id, trigger, state, timeout_sec, finished_at)
			VALUES ($1, $2, $3, 1, $4, 'api', 'succeeded', 60, $5)`, id, account.ID, triage, other, start)
		if i == 0 {
			exec(`INSERT INTO agent_run_fanouts (run_id, account_id, spec) VALUES ($1, $2, '{"count":2}')`, id, account.ID)
			continue
		}
		exec(`INSERT INTO agent_run_fanout_members (run_id, fanout_run_id, account_id, role, ordinal) VALUES ($1, $2, $3, 'candidate', $4)`, id, parent, account.ID, i)
		exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents, calls) VALUES ($1, $2, 10, 1)`, id, account.ID)
	}
	runs, err = s.Customer360TenantAgentRuns(ctx, account.ID, other, start, end)
	if err != nil || len(runs) != 1 || runs[0].Runs != 2 || runs[0].Succeeded != 1 || runs[0].AICostMillicents != 27 {
		t.Fatalf("fan-out runs = %+v, %v", runs, err)
	}
	totals, err = s.Customer360AccountAgentRuns(ctx, account.ID, start, end)
	if err != nil || totals[other] != (state.Customer360AgentTotals{Runs: 2, AICostMillicents: 27, BillableMBMS: 50}) {
		t.Fatalf("account totals with a fan-out = %+v, %v", totals, err)
	}
	if _, err := s.Customer360TenantAgentRuns(ctx, account.ID, tenant, end, start); err == nil {
		t.Fatal("inverted window accepted")
	}
}
