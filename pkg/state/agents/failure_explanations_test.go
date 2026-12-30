package agents_test

// adr: 20261224201600 — a group has one unfinished explanation, the day's
// limit holds, and the copied content goes when the run ends.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestFailureExplanations(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := uuid.NewString()
	exec(`INSERT INTO accounts (id, plan) VALUES ($1, 'pro')`, id)
	agent, _, err := s.CreateAgent(ctx, id, "triage", "", spec(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateAgent(ctx, id, "explainer", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	failed := uuid.NewString()
	exec(`INSERT INTO agent_runs (id, account_id, agent_id, agent_version, trigger, state, outcome_code, timeout_sec, finished_at, input_untrusted)
		VALUES ($1, $2, $3, 1, 'api', 'failed', 'exit_nonzero', 60, now(), true)`, failed, id, agent.ID)
	// The run's own events come first.
	const lastSeq = 1000 + api.AgentInsightSampleEventsMax + 2
	for seq := 1001; seq <= lastSeq; seq++ {
		exec(`INSERT INTO agent_run_events (run_id, seq, type, data) VALUES ($1, $2, 'tool_finished', '{"tool":"web_fetch","status":"error"}')`, failed, seq)
		exec(`INSERT INTO agent_run_event_contents (run_id, seq, input, output) VALUES ($1, $2, 'in', $3)`, failed, seq, strings.Repeat("x", 9000)+"end")
	}
	found, err := s.RunFailures(ctx, id, "triage", 7)
	if err != nil || len(found.Groups) != 1 {
		t.Fatalf("%+v %v", found, err)
	}
	evidence, err := s.FailureEvidence(ctx, id, "triage", found.Groups[0])
	if err != nil || len(evidence.Samples) != 1 || evidence.AgentID != agent.ID || evidence.PromptTemplate != spec().PromptTemplate {
		t.Fatalf("%+v %v", evidence, err)
	}
	sample, total := evidence.Samples[0], 0
	for _, e := range sample.Events {
		total += len(e.Input) + len(e.Output)
	}
	last := sample.Events[len(sample.Events)-1]
	if !sample.Untrusted || len(sample.Events) != api.AgentInsightSampleEventsMax || last.Seq != lastSeq ||
		len(last.Output) != api.AgentInsightPartMaxBytes || !strings.HasSuffix(last.Output, "end") || total != api.AgentInsightSampleMaxBytes {
		t.Fatalf("%d events, %d bytes, last %d", len(sample.Events), total, last.Seq)
	}

	group := found.Groups[0].ID
	start := func(group string) (agents.Run, bool, error) {
		return s.AdmitRun(ctx, agents.Admission{AccountID: id, Agent: "explainer", Trigger: "api", Inputs: json.RawMessage(`{"copied":"content"}`), Limits: roomy,
			Failure: &agents.FailureLink{AgentID: agent.ID, GroupID: group, Version: 1, Untrusted: true, HadContent: true, PerDay: 2}})
	}
	first, existing, err := start(group)
	if err != nil || existing {
		t.Fatal(existing, err)
	}
	if again, existing, err := start(group); err != nil || !existing || again.ID != first.ID {
		t.Fatalf("second request started %s %v %v", again.ID, existing, err)
	}
	if _, _, err := start("other"); err != nil {
		t.Fatal(err)
	}
	var limit *agents.LimitError
	if _, _, err := start("third"); !errors.As(err, &limit) || limit.Limit != "AgentInsightExplanationsPerDay" {
		t.Fatalf("over the day's limit: %v", err)
	}
	got, err := s.FailureExplanations(ctx, id, "triage", group)
	if err != nil || len(got) != 1 || got[0].RunID != first.ID || !got[0].Untrusted || !got[0].HadContent || got[0].State != agents.StateQueued || got[0].PromptTemplate != spec().PromptTemplate {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err := s.FailureExplanations(ctx, uuid.NewString(), "triage", group); err == nil {
		t.Fatalf("another account read %+v", got)
	}

	// Only a run whose every model call failed is the model's fault.
	modelCall := func(seq int, outcome string, want bool) {
		t.Helper()
		exec(`INSERT INTO agent_run_events (run_id, seq, type, data) VALUES ($1, $2, 'model_call', jsonb_build_object('outcome', $3::text))`, first.ID, seq, outcome)
		if got, err := s.FailureExplanations(ctx, id, "triage", group); err != nil || got[0].ModelFailed != want {
			t.Fatalf("after a call that ended as %s: %+v %v", outcome, got, err)
		}
	}
	if got[0].ModelFailed {
		t.Fatal("a run without model calls blames the model")
	}
	modelCall(2001, "error", true)
	modelCall(2002, "error", true)
	modelCall(2003, "known", false)

	inputs := func() (raw string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT inputs::text FROM agent_runs WHERE id = $1`, first.ID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if _, err := s.PruneTimelines(ctx); err != nil || !strings.Contains(inputs(), "content") {
		t.Fatalf("an unfinished run lost its inputs: %s %v", inputs(), err)
	}
	exec(`UPDATE agent_runs SET state = 'succeeded', finished_at = now() WHERE id = $1`, first.ID)
	if _, err := s.PruneTimelines(ctx); err != nil || inputs() != "{}" {
		t.Fatalf("a finished run kept %s %v", inputs(), err)
	}
}
