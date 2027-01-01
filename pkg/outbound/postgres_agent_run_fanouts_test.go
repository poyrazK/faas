package outbound

// adr: 20261224162000 — the members of a fan-out share its budget, and a run
// of a test command reaches no model.

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestPostgresAgentRunFanoutBudget(t *testing.T) {
	pool := agentRunsPool(t)
	ctx := context.Background()
	account, integration := uuid.NewString(), uuid.NewString()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO accounts (id) VALUES ($1)`, account)
	exec(`INSERT INTO outbound_integrations (id, account_id, enabled, owner_kind, ai_provider) VALUES ($1, $2, true, 'customer', 'openai')`, integration, account)
	store := agents.New(pool)
	agent, _, err := store.CreateAgent(ctx, account, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "go", TimeoutSec: 300, Integrations: map[string]string{"openai": integration}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api",
		Fanout: &api.AgentFanout{Count: 2, Pick: "cheapest", AIBudgetMillicents: 1000},
		Limits: agents.AdmitLimits{RunsPerDay: 10, QueuedMax: 10, TimeoutMaxSec: 3600, RAMMBMax: 4096, FanoutMax: 8}}); err != nil {
		t.Fatal(err)
	}
	a, err := NewPostgresAgentRuns(pool)
	if err != nil {
		t.Fatal(err)
	}
	var runs []AgentRunIdentity
	for range 2 {
		lease := uuid.NewString()
		claim, found, err := store.ClaimRun(ctx, "agentd-1", lease, time.Minute, func(string) int { return 5 })
		if err != nil || !found {
			t.Fatalf("claim %v %v", found, err)
		}
		if err := store.MarkRunning(ctx, claim.RunID, lease, "agents-1", "agent-"+claim.RunID, 900); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, AgentRunIdentity{AccountID: account, RunID: claim.RunID, LeaseToken: lease, AgentID: agent.ID, AgentVersion: 1})
	}
	reserve := func(run int, lease string, cost int64) bool {
		t.Helper()
		decision, err := a.ReserveAgentRunSpend(ctx, runs[run].RunID, account, lease, 900, cost, time.Now().Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		return decision.Granted
	}
	if !reserve(0, "a", 600) || reserve(1, "b", 600) || !reserve(1, "c", 400) {
		t.Fatal("reservations of two members passed the shared budget")
	}
	if err := a.SettleAgentRunSpend(ctx, runs[0].RunID, "a", 100); err != nil {
		t.Fatal(err)
	}
	if reserve(1, "d", 501) || !reserve(1, "e", 500) {
		t.Fatal("the budget is not settled spend plus reservations")
	}
	if reserve(0, "f", 1) {
		t.Fatal("a fan-out at its budget reserved another call")
	}

	// A refusal tells the tighter room and is kept as the run's last word.
	exec(`UPDATE agent_run_ai_spend SET spent_millicents = 100 WHERE run_id = $1`, runs[0].RunID)
	exec(`DELETE FROM agent_run_ai_reservations`)
	exec(`UPDATE agent_run_ai_spend SET spent_millicents = 850 WHERE run_id = $1`, runs[1].RunID)
	for budget, left := range map[int64]int64{900: 50, 870: 20, 2000: 50} { // the shared budget leaves 50
		decision, err := a.ReserveAgentRunSpend(ctx, runs[1].RunID, account, "g", budget, 60, time.Now().Add(time.Minute))
		if err != nil || decision.Granted || decision.LeftMillicents != left || decision.HeldMillicents != 0 {
			t.Errorf("own cap %d: %+v %v, want %d left", budget, decision, err, left)
		}
	}
	var refused bool
	if err := pool.QueryRow(ctx, `SELECT refused_at IS NOT NULL FROM agent_run_ai_spend WHERE run_id = $1`, runs[1].RunID).Scan(&refused); err != nil || !refused {
		t.Errorf("the refusal was not recorded: %v", err)
	}

	if _, ok, err := a.AuthorizeAgentRun(ctx, runs[0], integration); err != nil || !ok {
		t.Fatalf("a candidate cannot call its model: %v %v", ok, err)
	}
	exec(`INSERT INTO agent_run_overrides (run_id, account_id, test_command) VALUES ($1, $2, 'true')`, runs[0].RunID, account)
	if _, ok, err := a.AuthorizeAgentRun(ctx, runs[0], integration); err != nil || ok {
		t.Fatalf("a test command reached a model: %v %v", ok, err)
	}
}
