package outbound

// adr: 20261228150000 — amendment 1: a model grades outside traces from their
// recorded text, within the account's daily limit and the agent's budget.

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/agenttrace/intake"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestPostgresTraceScoring(t *testing.T) {
	m := newMemoryRuns(t)
	ctx := t.Context()
	s := PostgresTraceScoring{Backend: m.backend}
	claim := func() (AgentScoringJob, bool) {
		t.Helper()
		job, ok, err := s.ClaimAgentScoringJob(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return job, ok
	}
	end := func(job AgentScoringJob, result AgentScoringResult) {
		t.Helper()
		if err := s.FinishAgentScoringJob(ctx, job, result); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.store.SetExternalTraceContent(ctx, m.account, true); err != nil {
		t.Fatal(err)
	}
	if err := m.store.PutExternalScoring(ctx, m.account, agents.ExternalScoring{Agent: "bot", IntegrationID: m.model, Settings: api.AgentScoring{Model: "gpt-4o", Sample: 100,
		MonthlyBudgetMillicents: 1000, Criteria: []api.AgentScoringCriterion{{Name: "solved", Rubric: "Was it?"}}}}); err != nil {
		t.Fatal(err)
	}
	const first, second = "4bf92f3577b34da6a3ce929d0e0e4731", "4bf92f3577b34da6a3ce929d0e0e4732"
	at := time.Now().UTC().Add(-time.Hour)
	for i, trace := range []string{first, second} {
		span := func(id, parent, kind string, offset time.Duration, in, out string) intake.Span {
			return intake.Span{TraceID: trace, ID: strings.Repeat("0", 15) + id, ParentID: parent, Name: kind, Kind: kind, Agent: "bot", Tool: map[string]string{"tool": "search"}[kind],
				Start: at.Add(offset), End: at.Add(offset + time.Second), Input: agentcontent.Part{Text: in}, Output: agentcontent.Part{Text: out}}
		}
		root := strings.Repeat("0", 15) + "1"
		if _, err := m.store.AddExternalSpans(ctx, m.account, []intake.Span{span("1", "", intake.KindAgent, 0, "", ""),
			span("2", root, intake.KindModel, time.Second, "where is my parcel", "let me look"), span("3", root, intake.KindTool, 2*time.Second, `{"id":7}`, "lost"),
			span("4", root, intake.KindModel, 3*time.Second, "where is my parcel ... lost", "It is lost")}, agents.ExternalTraceLimits{Spans: 1000, ContentBytes: 1 << 20}); err != nil {
			t.Fatal(err)
		}
		m.exec(`UPDATE agent_traces SET settle_at = now(), updated_at = now() - interval '1 hour' WHERE settle_at IS NOT NULL`)
		if n, err := m.store.SettleExternalTraces(ctx); err != nil || n != 1 {
			t.Fatalf("settled %d, %v", n, err)
		}
		m.exec(`UPDATE agent_trace_gradings SET created_at = created_at - interval '1 minute' WHERE $1 = 0`, i)
	}

	job, ok := claim()
	if !ok || job.AgentID != "bot" || job.IntegrationID != m.model || job.Plan != api.PlanPro || job.Scoring.Model != "gpt-4o" || job.Request != "where is my parcel" ||
		job.Reply != "It is lost" || job.Steps != "model model:\nlet me look\ntool search:\n{\"id\":7}\nlost\nmodel model:\nIt is lost" {
		t.Fatalf("claimed %+v %v", job, ok)
	}
	if other, ok := claim(); ok {
		t.Fatalf("an account had a second trace leased: %+v", other)
	}
	done := AgentScoringResult{State: api.AgentGradingDone, Scores: []NewAgentScore{{Name: "solved", Value: 0.25, Reason: "Lost."}}, CostMillicents: 30, Graded: true}
	end(job, done)
	late := done
	late.Scores = []NewAgentScore{{Name: "solved", Value: 1}}
	end(job, late) // after its lease: paid for, but the grade stands
	scores, err := m.store.ExternalScores(ctx, m.account, first)
	if err != nil || len(scores) != 1 || scores[0].Value != 0.25 || scores[0].Source != api.AgentRunScoreSourceAuto || scores[0].Comment != "Lost." {
		t.Fatalf("scores %+v %v", scores, err)
	}

	// The runs and the traces share the day's limit.
	m.scored()
	m.finish("", false)
	if run, ok, err := m.backend.ClaimAgentScoringJob(ctx); err != nil || !ok || run.GradedToday == 0 {
		t.Errorf("a run after a graded trace %+v %v %v", run, ok, err)
	}

	// Nothing recorded is sent once recording is off.
	if err := m.store.SetExternalTraceContent(ctx, m.account, false); err != nil {
		t.Fatal(err)
	}
	job, ok = claim()
	if !ok || job.Request+job.Reply+job.Steps != "" || job.SpentMillicents != 60 || job.GradedToday == 0 {
		t.Fatalf("with recording off %+v %v", job, ok)
	}
	// A trace deleted meanwhile keeps no grade; what the call cost counts.
	if err := m.store.DeleteExternalTrace(ctx, m.account, second); err != nil {
		t.Fatal(err)
	}
	end(job, done)
	list, _, err := m.store.ExternalScorings(ctx, m.account)
	if err != nil || len(list) != 1 || list[0].SpentMillicents != 90 {
		t.Errorf("scoring %+v %v", list, err)
	}
	if _, ok := claim(); ok {
		t.Error("a deleted trace was claimed")
	}
}
