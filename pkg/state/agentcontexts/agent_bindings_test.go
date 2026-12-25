package agentcontexts_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// adr: 20261218233807 amendment 10 — a hosted agent names a package, keeps
// it across versions, and loses it with the package.
func TestAgentBindings(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO agents (id, account_id, name, state) VALUES
		('cccccccc-0000-0000-0000-000000000001', $1, 'triage', 'active'), ('cccccccc-0000-0000-0000-000000000002', $1, 'gone', 'deleted')`, acct); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "reviews", map[string]string{"instructions/a.md": "Be kind.\n"}), "", false); err != nil {
		t.Fatal(err)
	}
	b, err := s.SetAgentBinding(ctx, acct, "triage", "reviews", 0)
	if err != nil || b.Agent != "triage" || b.Context != "reviews@live" || b.PinnedTokens == 0 {
		t.Fatalf("SetAgentBinding = %+v, %v", b, err)
	}
	if b, err = s.SetAgentBinding(ctx, acct, "triage", "reviews", 1); err != nil || b.Context != "reviews@1" {
		t.Fatalf("rebind = %+v, %v", b, err)
	}
	for _, tc := range []struct{ name, account, agent, pkg string }{
		{"deleted agent", acct, "gone", "reviews"}, {"unknown agent", acct, "nope", "reviews"},
		{"unknown package", acct, "triage", "ghost"}, {"another account", other, "triage", "reviews"},
	} {
		if _, err := s.SetAgentBinding(ctx, tc.account, tc.agent, tc.pkg, 0); !errors.Is(err, agentcontexts.ErrNotFound) {
			t.Errorf("%s: err = %v; want ErrNotFound", tc.name, err)
		}
	}
	if err := s.DeleteAgentBinding(ctx, other, "triage"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("another account's delete = %v", err)
	}
	if list, err := s.ListBindings(ctx, acct); err != nil || len(list) != 1 || list[0].Agent != "triage" || list[0].App != "" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if err := s.Delete(ctx, acct, "reviews"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAgentBinding(ctx, acct, "triage"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("the binding outlived its package: %v", err)
	}
}

// A version a hosted agent pins is kept until the agent is deleted.
func TestDeletedAgentReleasesItsVersion(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO agents (id, account_id, name) VALUES ('cccccccc-0000-0000-0000-000000000001', $1, 'triage')`, acct); err != nil {
		t.Fatal(err)
	}
	n := 0
	push := func(times int) {
		t.Helper()
		for range times {
			n++
			if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "reviews", map[string]string{"a.md": fmt.Sprint(n)}), "", true); err != nil {
				t.Fatal(err)
			}
		}
	}
	kept := func() (kept bool) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_context_package_versions WHERE version = 1)`).Scan(&kept); err != nil {
			t.Fatal(err)
		}
		return kept
	}
	push(1)
	if _, err := s.SetAgentBinding(ctx, acct, "triage", "reviews", 1); err != nil {
		t.Fatal(err)
	}
	push(api.AgentContextVersionsMax + 2)
	if !kept() {
		t.Fatal("a pinned version was removed")
	}
	if _, err := pool.Exec(ctx, `UPDATE agents SET state = 'deleted'`); err != nil {
		t.Fatal(err)
	}
	push(1)
	if kept() {
		t.Fatal("a deleted agent still keeps its version")
	}
}

func TestRecordAgentRunOutcomes(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	id := func(n string) string { return "dddddddd-0000-0000-0000-00000000000" + n }
	for n, state := range map[string]string{"1": "succeeded", "2": "timed_out", "3": "cancelled", "4": "running", "5": "failed"} {
		if _, err := pool.Exec(ctx, `INSERT INTO agent_runs (id, account_id, state) VALUES ($1, $2, $3)`, id(n), acct, state); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO agent_context_runs (account_id, run_key, source) VALUES ($1, 'agent-run:' || $2::text, 'agent_run')`, acct, id(n)); err != nil {
			t.Fatal(err)
		}
	}
	// A key a builder chose, another account's run, and an outcome already
	// recorded are left alone.
	if _, err := pool.Exec(ctx, `INSERT INTO agent_context_runs (account_id, run_key, source) VALUES
		($1, 'agent-run:not-a-uuid', 'agent_run'), ($2, 'agent-run:' || $3::text, 'agent_run')`, acct, other, id("1")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetOutcome(ctx, acct, "agent-run:"+id("5"), api.AgentContextOutcomeRequest{Result: "success", Note: "a person fixed it"}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.RecordAgentRunOutcomes(ctx, time.Now(), 100); err != nil || n != 3 {
		t.Fatalf("recorded %d, %v; want 3", n, err)
	}
	if n, err := s.RecordAgentRunOutcomes(ctx, time.Now(), 100); err != nil || n != 0 {
		t.Fatalf("a second pass recorded %d, %v", n, err)
	}
	list, err := s.ListRuns(ctx, acct, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range list.Runs {
		if r.Outcome != nil {
			got[r.Key] = r.Outcome.Result
		}
	}
	for n, want := range map[string]string{"1": "success", "2": "failure", "3": "abandoned", "4": "", "5": "success"} {
		if got["agent-run:"+id(n)] != want {
			t.Errorf("run %s outcome %q, want %q", n, got["agent-run:"+id(n)], want)
		}
	}
}
