package agents_test

// adr: 20270102120000: sold runs count once, in the month they finish, with
// what they charged and what they cost the seller.

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestAgentEarnings(t *testing.T) {
	s, pool := selling(t, 500, agents.PlanAgentSpec{})
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	month := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	next := month.AddDate(0, 1, 0)
	// run is a finished sold run with its costs, and its charge unless reason
	// is empty.
	run := func(tenantID, key, state string, at time.Time, ai, memory, amount int64, reason string) string {
		t.Helper()
		r, _, err := start(s, tenantID, key)
		if err != nil {
			t.Fatal(err)
		}
		exec(`UPDATE agent_runs SET state = $2, started_at = $3, finished_at = $3 WHERE id = $1`, r.ID, state, at)
		exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, calls, spent_millicents) VALUES ($1, $2, 1, $3)`, r.ID, account, ai)
		exec(`INSERT INTO agent_run_usage (run_id, account_id, method, samples, expected_samples, measured_ms, paused_ms, private_mb_ms, unpaused_private_mb_ms, billable_mb_ms, peak_private_mb, cold_boot)
			VALUES ($1, $2, 1, 1, 1, 1, 0, $3, $3, $3, 1, false)`, r.ID, account, memory)
		if reason != "" {
			exec(`INSERT INTO agent_run_charges (run_id, account_id, tenant_id, agent_id, offer_revision, pricing_model, amount_millicents, reason, finished_at)
				SELECT id, account_id, tenant_id, agent_id, offer_revision, 'per_run', $2, $3, finished_at FROM agent_runs WHERE id = $1`, r.ID, amount, reason)
		}
		return r.ID
	}
	run(tenant, "first moment", "succeeded", month, 100, 10, 500, "succeeded")
	waived := run(tenant, "waived", "succeeded", month.Add(time.Hour), 100, 10, 500, "succeeded")
	exec(`INSERT INTO agent_run_charge_waivers (run_id, account_id, reason) VALUES ($1, $2, 'sorry')`, waived, account)
	run(tenant, "failed", "failed", month.Add(time.Hour), 70, 10, 0, "not_succeeded")
	run(neighbor, "trial", "succeeded", month.Add(time.Hour), 30, 10, 0, "trial")
	run(neighbor, "included", "succeeded", month.Add(time.Hour), 30, 10, 0, "included")
	run(neighbor, "not charged yet", "succeeded", next.Add(-time.Second), 5, 10, 0, "")
	run(neighbor, "next month", "succeeded", next, 9999, 9999, 500, "succeeded")
	// The seller's own run costs money, but nobody bought it.
	own := admit(t, s, agents.Admission{})
	exec(`UPDATE agent_runs SET state = 'succeeded', started_at = $2, finished_at = $2 WHERE id = $1`, own.ID, month.Add(time.Hour))

	get := func(agent string) []agents.Earnings {
		t.Helper()
		out, err := s.AgentEarnings(ctx, account, agent, month, next)
		if err != nil {
			t.Fatal(err)
		}
		slices.SortFunc(out, func(a, b agents.Earnings) int { return int(b.RevenueMillicents - a.RevenueMillicents) })
		for i := range out {
			if out[i].AgentID == "" {
				t.Fatalf("no agent id: %+v", out[i])
			}
			out[i].AgentID = ""
		}
		return out
	}
	all := agents.Earnings{AgentName: "triage", Runs: 6, Customers: 2, Succeeded: 5, Charged: 1, Trial: 1, Included: 1, Pending: 1,
		RevenueMillicents: 500, WaivedMillicents: 500, AICostMillicents: 335, BillableMBMS: 60}
	if got := get(""); !slices.Equal(got, []agents.Earnings{all}) {
		t.Fatalf("earnings = %+v\nwant %+v", got, all)
	}
	split := []agents.Earnings{
		{AgentName: "triage", TenantID: tenant, TenantName: "Acme", Runs: 3, Customers: 1, Succeeded: 2, Charged: 1, RevenueMillicents: 500, WaivedMillicents: 500, AICostMillicents: 270, BillableMBMS: 30},
		{AgentName: "triage", TenantID: neighbor, TenantName: "Acme", Runs: 3, Customers: 1, Succeeded: 3, Trial: 1, Included: 1, Pending: 1, AICostMillicents: 65, BillableMBMS: 30},
	}
	if got := get("triage"); !slices.Equal(got, split) {
		t.Fatalf("by customer = %+v\nwant %+v", got, split)
	}
	if got := get("other"); len(got) != 0 {
		t.Fatalf("another agent = %+v", got)
	}
	if got, err := s.AgentEarnings(ctx, tenant, "", month, next); err != nil || len(got) != 0 {
		t.Fatalf("another account reads %+v, %v", got, err)
	}

	// Calls on the customer's own key cost the seller nothing.
	exec(`UPDATE agent_offer_revisions SET model_key = 'customer'`)
	if got := get(""); len(got) != 1 || got[0].AICostMillicents != 0 || got[0].BillableMBMS != 60 {
		t.Fatalf("on the customer's key = %+v", got)
	}
	// A deleted agent earned what it earned, but its name is free.
	exec(`UPDATE agents SET state = 'deleted', deleted_at = now() WHERE name = 'triage'`)
	if got := get(""); len(got) != 1 || !got[0].Deleted {
		t.Fatalf("after the agent is gone = %+v", got)
	}
	if got := get("triage"); len(got) != 0 {
		t.Fatalf("the name of a deleted agent = %+v", got)
	}
}
