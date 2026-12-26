package agents_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261222121500 — amendment 3: versions are compared by the runs that
// say something about them, and a tool's failures come from the timelines.
func TestAgentStats(t *testing.T) {
	r := newRollout(t) // version 1: 4 runs succeeded at 1000 each
	ctx := context.Background()
	r.release("two", nil)
	for _, end := range []struct{ state, outcome string }{
		{agents.StateSucceeded, ""}, {agents.StateFailed, "exit_code"}, {agents.StateFailed, "transport_failed"}, {agents.StateCancelled, ""},
	} {
		if r.runs(1, 2) != 1 {
			t.Fatal("the new version did not take the run")
		}
		r.finish(2, end.state, end.outcome, 500)
	}
	event := func(kind, data string) {
		t.Helper()
		if _, err := r.pool.Exec(ctx, `SELECT append_agent_run_event($1::uuid, $2::uuid, $3, $4::jsonb, 1000)`, r.lastID, account, kind, data); err != nil {
			t.Fatal(err)
		}
	}
	event("model_call", `{"tool_calls":[{"id":"a","name":"Bash"},{"id":"b","name":"Bash"},{"name":"NoID"}]}`)
	event("model_call", `{"outcome":"error","tool_results":[{"id":"a"},{"id":"b","error":true}]}`)
	event("model_call", `{"tool_results":[{"id":"a"},{"id":"b","error":true}],"tool_calls":null}`)
	event("tool_finished", `{"tool":"web_fetch","status":"ok"}`)
	event("tool_finished", `{"tool":"web_fetch","status":"failed"}`)

	stats, err := r.s.Stats(ctx, account, "triage", time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if stats.Runs != 8 || stats.ToolRuns != 8 || len(stats.Versions) != 2 {
		t.Fatalf("stats = %+v", stats)
	}
	for i, want := range []api.AgentVersionStats{
		{Version: 2, Runs: 4, Succeeded: 1, Failed: 1, ModelSpendMillicents: 2000},
		{Version: 1, Runs: 4, Succeeded: 4, ModelSpendMillicents: 4000},
	} {
		if got := stats.Versions[i]; got != want {
			t.Errorf("version %d = %+v, want %+v", want.Version, got, want)
		}
	}
	want := []api.AgentToolStats{{Name: "Bash", Where: "harness", Calls: 2, Failed: 1}, {Name: "web_fetch", Where: "gregale", Calls: 2, Failed: 1}, {Name: "NoID", Where: "harness", Calls: 1}}
	if !reflect.DeepEqual(stats.Tools, want) {
		t.Errorf("tools = %+v, want %+v", stats.Tools, want)
	}
	if later, err := r.s.Stats(ctx, account, "triage", time.Now().Add(time.Hour)); err != nil || later.Runs != 0 || later.Versions == nil || later.Tools == nil {
		t.Errorf("no runs gave %+v, %v", later, err)
	}
	if _, err := r.s.Stats(ctx, account, "nobody", time.Now()); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("an unknown agent gave %v", err)
	}
}
