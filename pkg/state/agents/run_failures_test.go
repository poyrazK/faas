package agents_test

// adr: 20261224201600 — runs that failed the same way are one group, runs
// that are not the agent's failures are in none, and a group is resolved by
// newer versions' runs only.

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestRunFailures(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	account, other := uuid.NewString(), uuid.NewString()
	for _, id := range []string{account, other} {
		if _, err := pool.Exec(ctx, `INSERT INTO accounts (id, plan) VALUES ($1, 'pro')`, id); err != nil {
			t.Fatal(err)
		}
	}
	agent, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddVersion(ctx, account, "triage", spec(), 10); err != nil {
		t.Fatal(err)
	}
	// add inserts n runs that finished hoursAgo, each with its tool events.
	add := func(n, version, hoursAgo int, trigger, state, code string, exit *int, events ...string) {
		t.Helper()
		for range n {
			id := uuid.NewString()
			if _, err := pool.Exec(ctx, `INSERT INTO agent_runs (id, account_id, agent_id, agent_version, trigger, state, outcome_code, exit_code, timeout_sec, queued_at, finished_at)
				VALUES ($1, $2, $3, $4, $5, $6, nullif($7, ''), $8, 60, now() - make_interval(hours => $9), now() - make_interval(hours => $9))`,
				id, account, agent.ID, version, trigger, state, code, exit, hoursAgo); err != nil {
				t.Fatal(err)
			}
			for i, event := range events {
				kind, data := "tool_finished", event
				if event == "refused" {
					kind, data = "tool_refused", `{"tool":"web_fetch"}`
				}
				if _, err := pool.Exec(ctx, `INSERT INTO agent_run_events (run_id, seq, type, data) VALUES ($1, $2, $3, $4::jsonb)`, id, i+1000, kind, data); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	read := func(days int) agents.RunFailures {
		t.Helper()
		got, err := s.RunFailures(ctx, account, "triage", days)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read(7); got.Failed != 0 || len(got.Groups) != 0 {
		t.Fatalf("no runs: %+v", got)
	}

	one := 1
	const okEvent, badEvent = `{"tool":"web_fetch","status":"ok"}`, `{"tool":"web_fetch","status":"error"}`
	add(6, 1, 10, "api", "failed", "exit_nonzero", &one, badEvent, okEvent)
	add(2, 1, 9, "api", "failed", "exit_nonzero", &one, badEvent, "refused")
	add(1, 1, 8, "api", "timed_out", "timeout", nil, okEvent)
	add(1, 1, 24*10, "api", "out_of_memory", "oom", nil)
	add(1, 1, 1, "api", "cancelled", "cancelled", nil)
	add(1, 1, 1, "dev", "failed", "exit_nonzero", &one)
	add(1, 1, 1, "test", "failed", "exit_nonzero", &one)
	add(3, 1, 1, "api", "succeeded", "", nil)

	got := read(7)
	if got.Finished != 12 || got.Failed != 9 || len(got.Groups) != 3 {
		t.Fatalf("%+v", got)
	}
	first := got.Groups[0]
	if first.Runs != 6 || first.Tool != "web_fetch" || first.ToolStatus != "error" || first.ExitCode == nil || *first.ExitCode != 1 ||
		len(first.RunIDs) != api.AgentInsightSamplesMax || first.Resolved || first.ID == got.Groups[1].ID {
		t.Fatalf("first %+v", first)
	}
	if g := got.Groups[1]; g.Runs != 2 || g.ToolStatus != "refused" {
		t.Fatalf("second %+v", g)
	}
	if g := got.Groups[2]; g.State != "timed_out" || g.Tool != "" || g.ExitCode != nil {
		t.Fatalf("third %+v", g)
	}
	if got := read(30); len(got.Groups) != 4 {
		t.Fatalf("30 days: %+v", got)
	}

	// More runs of the same version resolve nothing; a newer version's do.
	add(api.AgentInsightResolveRuns, 1, 1, "api", "succeeded", "", nil)
	add(api.AgentInsightResolveRuns-1, 2, 1, "api", "succeeded", "", nil)
	if read(7).Groups[0].Resolved {
		t.Fatal("resolved too early")
	}
	add(1, 2, 1, "api", "succeeded", "", nil)
	if g := read(7).Groups[0]; !g.Resolved || g.ID != first.ID {
		t.Fatalf("not resolved: %+v", g)
	}
	// It opens again when it returns.
	add(1, 2, 0, "api", "failed", "exit_nonzero", &one, badEvent)
	if g := read(7).Groups[0]; g.Resolved || g.Runs != 7 || g.LastVersion != 2 {
		t.Fatalf("not open again: %+v", g)
	}
	if _, err := s.RunFailures(ctx, other, "triage", 7); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account: %v", err)
	}
}
