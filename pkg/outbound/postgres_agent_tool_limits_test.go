package outbound

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func limitedRun(ctx context.Context, t *testing.T, pool *pgxpool.Pool) (AgentRunIdentity, *PostgresAgentRuns) {
	t.Helper()
	account := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (id, plan) VALUES ($1, 'scale')`, account); err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	agent, _, err := store.CreateAgent(ctx, account, "payer", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"}, PromptTemplate: "go", TimeoutSec: 300}, 10)
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := store.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "payer", Trigger: "api",
		Limits: agents.AdmitLimits{RunsPerDay: 10, QueuedMax: 10, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
	if err != nil {
		t.Fatal(err)
	}
	lease := uuid.NewString()
	if _, found, err := store.ClaimRun(ctx, "agentd-1", lease, time.Minute, func(string) int { return 5 }); err != nil || !found {
		t.Fatalf("claim %v %v", found, err)
	}
	if err := store.MarkRunning(ctx, run.ID, lease, "agents-1", "agent-"+run.ID, 1000); err != nil {
		t.Fatal(err)
	}
	a, err := NewPostgresAgentRuns(pool)
	if err != nil {
		t.Fatal(err)
	}
	return AgentRunIdentity{AccountID: account, RunID: run.ID, LeaseToken: lease, AgentID: agent.ID, AgentVersion: 1}, a
}

// adr: 20261228090000 — on Postgres, a run never passes a tool's limit
// however many calls arrive at once, a refused call counts nowhere, and the
// sum is exact.
func TestPostgresAgentToolLimits(t *testing.T) {
	pool := agentRunsPool(t)
	ctx := context.Background()
	sum := func(limit string) *api.AgentToolSum {
		return &api.AgentToolSum{Argument: "amount", Max: json.Number(limit)}
	}
	for name, tc := range map[string]struct {
		limit    api.AgentToolLimit
		amount   string
		approved bool
		budget   int
		want     int
		refused  ReservedCall
		total    string
	}{
		"calls":              {limit: api.AgentToolLimit{Tool: "refund", Calls: 3}, amount: "0", budget: 100, want: 3, refused: CallOverLimit, total: "0"},
		"sum":                {limit: api.AgentToolLimit{Tool: "refund", Sum: sum("1")}, amount: "0.1", budget: 100, want: 10, refused: CallOverLimit, total: "1.0"},
		"budget first":       {limit: api.AgentToolLimit{Tool: "refund", Calls: 10}, amount: "0", budget: 2, want: 2, refused: CallOverBudget, total: "0"},
		"approved past it":   {limit: api.AgentToolLimit{Tool: "refund", Calls: 3, Over: api.AgentCapabilityApprove}, amount: "0", approved: true, budget: 100, want: 20, total: "0"},
		"approved past deny": {limit: api.AgentToolLimit{Tool: "refund", Calls: 3}, amount: "0", approved: true, budget: 100, want: 3, refused: CallOverLimit, total: "0"},
	} {
		t.Run(name, func(t *testing.T) {
			run, a := limitedRun(ctx, t, pool)
			use := ToolUse{Tool: "refund", Limit: tc.limit, Amount: tc.amount, Approved: tc.approved}
			if over, err := a.ToolLimitReached(ctx, run, use); err != nil || over {
				t.Fatalf("a fresh run is over its limit: %v %v", over, err)
			}
			var mu sync.Mutex
			var wg sync.WaitGroup
			got := map[ReservedCall]int{}
			for range 20 {
				wg.Go(func() {
					out, err := a.ReserveLimitedToolCall(ctx, run, tc.budget, false, use)
					if err != nil {
						t.Error(err)
					}
					mu.Lock()
					got[out]++
					mu.Unlock()
				})
			}
			wg.Wait()
			if got[CallReserved] != tc.want || tc.want < 20 && got[tc.refused] != 20-tc.want {
				t.Fatalf("outcomes %v, want %d reserved", got, tc.want)
			}
			var calls, charged int
			var total string
			if err := pool.QueryRow(ctx, `SELECT u.calls, u.amount::text, s.tool_calls FROM agent_run_tool_usage u
				JOIN agent_run_capability_summaries s USING (run_id) WHERE u.run_id = $1`, run.RunID).Scan(&calls, &total, &charged); err != nil {
				t.Fatal(err)
			}
			if calls != tc.want || charged != tc.want || total != tc.total {
				t.Fatalf("counted %d calls and %s, charged %d; want %d and %s", calls, total, charged, tc.want, tc.total)
			}
			if over, err := a.ToolLimitReached(ctx, run, use); err != nil || over != (tc.refused != CallOverBudget) {
				t.Fatalf("after the calls: over=%v %v", over, err)
			}
			lost := run
			lost.LeaseToken = uuid.NewString()
			if _, err := a.ReserveLimitedToolCall(ctx, lost, tc.budget, false, use); err == nil {
				t.Fatal("a caller without the lease counted a call")
			}
		})
	}
}

// The approval says which rule holds the call.
func TestPostgresApprovalKeepsRuleDetail(t *testing.T) {
	pool := agentRunsPool(t)
	ctx := context.Background()
	run, a := limitedRun(ctx, t, pool)
	req := approvalRequest("refund", []byte(`{"amount":70}`))
	req.Reason, req.Detail = api.AgentRunApprovalReasonRule, "amount more_than 50"
	if _, err := a.RequestApproval(ctx, run, req); err != nil {
		t.Fatal(err)
	}
	items, err := agents.New(pool).RunApprovals(ctx, run.AccountID, run.RunID)
	if err != nil || len(items) != 1 || items[0].Reason != req.Reason || items[0].Detail != req.Detail {
		t.Fatalf("%+v %v", items, err)
	}
}
