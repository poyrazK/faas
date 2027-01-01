package agents_test

// adr: 20261228150000

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/agenttrace/estimate"
	"github.com/onebox-faas/faas/pkg/agenttrace/intake"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// toolSpan is a finished tool call with what it read and returned.
func toolSpan(trace string, id int, at time.Time, tool, in, out string) intake.Span {
	return outsideSpan(trace, id, "", at, func(s *intake.Span) {
		s.Kind, s.Tool, s.Agent = intake.KindTool, tool, "triage"
		s.Input, s.Output = agentcontent.Part{Text: in}, agentcontent.Part{Text: out}
	})
}

func addOutside(t *testing.T, s *agents.Store, spans ...intake.Span) {
	t.Helper()
	if _, err := s.AddExternalSpans(context.Background(), account, spans, agents.ExternalTraceLimits{Spans: 10_000, ContentBytes: 1 << 20}); err != nil {
		t.Fatal(err)
	}
}

// settle lets every trace be quiet for long enough and settles them all.
func settleTraces(t *testing.T, pool *pgxpool.Pool, s *agents.Store) int {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `UPDATE agent_traces SET unsettled_since=now()-interval '1 hour' WHERE unsettled_since IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	n, err := s.SettleExternalTraces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// A trace's loop is found once no step came for a while, from calls whose
// results differ only in times.
func TestExternalTraceLoops(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	if err := s.SetExternalTraceContent(ctx, account, true); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Hour)
	second := func(i int) time.Time { return at.Add(time.Duration(i) * time.Second) }
	n := api.AgentRunLoopRepeatsMin
	for i := range n {
		addOutside(t, s, toolSpan(trace1, i+1, second(i), "search", `{"q":"a"}`, fmt.Sprintf("nothing found in %d ms", 100+i)),
			toolSpan(trace2, i+1, second(i), "search", `{"q":"a"}`, fmt.Sprintf("page %d", i)),
			toolSpan(trace3, i+1, second(i), "login", "[REDACTED]", "no"))
	}
	if n, err := s.SettleExternalTraces(ctx); err != nil || n != 0 {
		t.Fatalf("%d traces settled while they may still grow, %v", n, err)
	}
	if got := settleTraces(t, pool, s); got != 3 {
		t.Fatalf("settled %d traces, want 3", got)
	}
	for trace, want := range map[string]string{trace1: fmt.Sprintf("search %d 1", n), trace2: " 0 0", trace3: " 0 0"} {
		got, _, err := s.ExternalTrace(ctx, account, trace)
		if loop := fmt.Sprint(got.Loop.Tool, " ", got.Loop.Repeats, " ", got.Loop.Calls); err != nil || loop != want {
			t.Errorf("trace %s: loop %q, %v, want %q", trace, loop, err, want)
		}
	}
	if got := settleTraces(t, pool, s); got != 0 {
		t.Errorf("settled %d traces again", got)
	}
	addOutside(t, s, toolSpan(trace1, 99, second(99), "search", `{"q":"a"}`, "nothing found in 5 ms"))
	if got := settleTraces(t, pool, s); got != 1 {
		t.Errorf("a trace that grew was settled %d times", got)
	}
	if got, _, err := s.ExternalTrace(ctx, account, trace1); err != nil || got.Loop.Repeats != n+1 {
		t.Errorf("after one more call: %+v, %v", got, err)
	}
}

func outsideModel(trace string, id int, at time.Time, model string, in, out int64) intake.Span {
	return outsideSpan(trace, id, "", at, func(s *intake.Span) {
		s.Kind, s.Agent, s.Provider, s.Model, s.InputTokens, s.OutputTokens = intake.KindModel, "triage", "anthropic", model, in, out
	})
}

const knownModel = "claude-sonnet-4-5"

func TestExternalTraceCostAndScores(t *testing.T) {
	_, s := deployFixture(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour)
	price, ok := estimate.Cost("anthropic", knownModel, 1000, 200, 0)
	if !ok || price == 0 {
		t.Fatalf("%s has no price", knownModel)
	}
	call := outsideModel(trace1, 1, at, knownModel, 1000, 200)
	addOutside(t, s, call, outsideModel(trace1, 2, at, "house-model", 10, 10), outsideModel(trace2, 1, at, knownModel, 1000, 200))
	addOutside(t, s, call) // sent again
	got, spans, err := s.ExternalTrace(ctx, account, trace1)
	if err != nil || got.CostMicros != price || got.UnpricedCalls != 1 || spans[0].CostMicros == nil || *spans[0].CostMicros != price || spans[1].CostMicros != nil {
		t.Fatalf("trace %+v, steps %+v, %v; want %d", got, spans, err, price)
	}

	put := func(trace, name, source, rater string, value float64) {
		t.Helper()
		if _, err := s.PutExternalScore(ctx, account, trace, agents.Score{Name: name, Source: source, Rater: rater, Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	put(trace1, "solved", "api", "a", 0)
	put(trace1, "solved", "api", "a", 0.4) // replaces
	put(trace1, "solved", "api", "b", 0.8)
	put(trace2, "solved", "api", "a", 1)
	if list, err := s.ExternalScores(ctx, account, trace1); err != nil || len(list) != 2 || list[0].Value != 0.4 {
		t.Errorf("scores %+v, %v", list, err)
	}
	stats, err := s.ExternalTraceStats(ctx, account, "triage", at.Add(-time.Hour))
	if err != nil || len(stats) != 1 || stats[0].EstimatedCostMillicents != estimate.Millicents(2*price) || stats[0].UnpricedModelCalls != 1 ||
		len(stats[0].Scores) != 1 || stats[0].Scores[0].Traces != 2 || fmt.Sprintf("%.2f", stats[0].Scores[0].Average) != "0.80" {
		t.Errorf("stats %+v, %v", stats, err)
	}
	days, err := s.ExternalDailyStats(ctx, account, "triage", at)
	if err != nil || len(days) != 1 || days[0].Runs != 2 || days[0].CostMillicents != estimate.Millicents(2*price) || len(days[0].Scores) != 1 || days[0].Scores[0].Runs != 2 {
		t.Errorf("days %+v, %v", days, err)
	}
	if _, err := s.PutExternalScore(ctx, other, trace1, agents.Score{Name: "x", Source: "api"}); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account scored the trace: %v", err)
	}
	if _, err := s.ExternalScores(ctx, other, trace1); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account read the scores: %v", err)
	}
	if err := s.DeleteExternalScore(ctx, other, trace1, "solved", nil); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account deleted the scores: %v", err)
	}
	rater := "a"
	if err := s.DeleteExternalScore(ctx, account, trace1, "solved", &rater); err != nil {
		t.Error(err)
	}
	if list, err := s.ExternalScores(ctx, account, trace1); err != nil || len(list) != 1 || list[0].Rater != "b" {
		t.Errorf("scores after a delete %+v, %v", list, err)
	}
}

func TestExternalTraceSearch(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	if err := s.SetExternalTraceContent(ctx, account, true); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Hour)
	addOutside(t, s, toolSpan(trace1, 1, at, "search", "100%_sure", "Permission DENIED"))
	long := outsideModel(trace2, 1, at, knownModel, 1_000_000, 1000)
	long.End = at.Add(time.Minute)
	addOutside(t, s, long)
	for i := range api.AgentRunLoopRepeatsMin {
		addOutside(t, s, toolSpan(trace3, i+1, at.Add(time.Duration(i)*time.Millisecond), "poll", "x", "y"))
	}
	settleTraces(t, pool, s)
	if _, err := s.PutExternalScore(ctx, account, trace1, agents.Score{Name: "solved", Source: "api", Value: 0.2}); err != nil {
		t.Fatal(err)
	}
	yes, no, half := true, false, 0.5
	for name, tc := range map[string]struct {
		search api.AgentSearch
		want   string
	}{
		"tool":           {api.AgentSearch{Tool: "search"}, trace1},
		"model":          {api.AgentSearch{Model: knownModel}, trace2},
		"cost":           {api.AgentSearch{MinCostMillicents: 1}, trace2},
		"too much cost":  {api.AgentSearch{MinCostMillicents: 1 << 40}, ""},
		"duration":       {api.AgentSearch{MinDuration: time.Minute}, trace2},
		"looped":         {api.AgentSearch{Looped: &yes}, trace3},
		"not looped":     {api.AgentSearch{Looped: &no, Tool: "search"}, trace1},
		"text":           {api.AgentSearch{Text: "permission denied"}, trace1},
		"text, literal":  {api.AgentSearch{Text: "100%_s"}, trace1},
		"text, no match": {api.AgentSearch{Text: "1%_sure"}, ""},
		"low score":      {api.AgentSearch{ScoreBelow: &half}, trace1},
		"other score":    {api.AgentSearch{ScoreBelow: &half, Score: "tone"}, ""},
		"until":          {api.AgentSearch{Until: at.Add(-time.Hour)}, ""},
		"since, tool":    {api.AgentSearch{Since: at.Add(-time.Hour), Tool: "poll"}, trace3},
		"both must hold": {api.AgentSearch{Tool: "poll", Model: knownModel}, ""},
	} {
		list, err := s.ExternalTraces(ctx, account, agents.ExternalTraceFilter{AgentSearch: tc.search, Limit: 10})
		got := ""
		for _, one := range list {
			got += one.ID
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: %q, %v, want %q", name, got, err, tc.want)
		}
		if list, err := s.ExternalTraces(ctx, other, agents.ExternalTraceFilter{AgentSearch: tc.search, Limit: 10}); err != nil || len(list) != 0 {
			t.Errorf("%s: another account found %d traces, %v", name, len(list), err)
		}
	}
}

// A sample of 100 queues every quiet trace with an agent's settings once, and
// people's scores are compared with the model's.
func TestExternalScoring(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	if err := s.SetExternalTraceContent(ctx, account, true); err != nil {
		t.Fatal(err)
	}
	integration := "77777777-7777-7777-7777-777777777777"
	settings := api.AgentScoring{Model: "m", Sample: 100, MonthlyBudgetMillicents: 1000, Criteria: []api.AgentScoringCriterion{{Name: "solved", Rubric: "was it?"}}}
	put := func(agent string, in api.AgentScoring) error {
		return s.PutExternalScoring(ctx, account, agents.ExternalScoring{Agent: agent, IntegrationID: integration, Settings: in})
	}
	if err := put("triage", settings); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Minute)
	addOutside(t, s, toolSpan(trace1, 1, at, "search", "a", "b"), toolSpan(trace2, 1, at, "search", "a", "b"), outsideSpan(trace3, 1, "", at, nil))
	settleTraces(t, pool, s)
	queued := func() (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_trace_gradings WHERE agent='triage' AND state='pending'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := queued(); got != 2 {
		t.Fatalf("%d traces wait for grades, want 2", got)
	}
	for trace, model := range map[string]float64{trace1: 0.9, trace2: 0.5} {
		if _, err := s.PutExternalScore(ctx, account, trace, agents.Score{Name: "solved", Source: "auto", Value: model}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_trace_gradings SET state='done', finished_at=now(), claimed_at=now()`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutExternalScore(ctx, account, trace1, agents.Score{Name: "solved", Source: "api", Value: 0.1}); err != nil {
		t.Fatal(err)
	}
	read := func() agents.ExternalScoring {
		t.Helper()
		list, _, err := s.ExternalScorings(ctx, account)
		if err != nil || len(list) != 1 {
			t.Fatalf("%+v, %v", list, err)
		}
		return list[0]
	}
	got := read()
	if len(got.Traces) != 1 || got.Traces[0].Runs != 2 || len(got.Check.Agreement) != 1 || got.Check.Agreement[0].Runs != 1 || got.Check.Agreement[0].Near != 0 ||
		got.Check.Agreement[0].Furthest[0].ID != trace1 || len(got.Check.Unchecked) != 1 || got.Check.Unchecked[0] != trace2 {
		t.Errorf("scoring %+v", got)
	}
	// Another budget keeps the comparison, and another rubric starts a new one.
	settings.MonthlyBudgetMillicents = 2000
	if err := put("triage", settings); err != nil || len(read().Check.Agreement) != 1 {
		t.Errorf("after a new budget: %+v, %v", read(), err)
	}
	settings.Criteria[0].Rubric = "was it really?"
	if err := put("triage", settings); err != nil || len(read().Check.Agreement) != 0 {
		t.Errorf("after a new rubric: %+v, %v", read(), err)
	}

	addOutside(t, s, toolSpan("4bf92f3577b34da6a3ce929d0e0e4799", 1, at, "search", "a", "b"))
	settleTraces(t, pool, s)
	if got := queued(); got != 1 {
		t.Fatalf("%d traces wait for grades, want 1", got)
	}
	if err := s.DeleteExternalScoring(ctx, other, "triage"); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account deleted it: %v", err)
	}
	if err := s.DeleteExternalScoring(ctx, account, "triage"); err != nil || queued() != 0 {
		t.Errorf("deleted with %d traces waiting, %v", queued(), err)
	}
	for i := range api.AgentTraceScoringAgentsMax {
		if err := put(fmt.Sprintf("agent-%d", i), settings); err != nil {
			t.Fatal(err)
		}
	}
	var limit *agents.LimitError
	if err := put("one-more", settings); !errors.As(err, &limit) {
		t.Errorf("one agent too many: %v", err)
	}
	if err := put("agent-0", settings); err != nil {
		t.Errorf("a change of one of them: %v", err)
	}
}
