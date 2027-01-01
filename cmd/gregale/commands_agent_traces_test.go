package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261228150000
func TestAgentTrace(t *testing.T) {
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	at := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	trace := api.AgentTrace{ID: id, Agent: "triage\x1b[31m", Failed: true, StartedAt: at, EndedAt: at.Add(3 * time.Second), ModelCalls: 2, InputTokens: 10, OutputTokens: 5,
		EstimatedCostMillicents: 1_500, Loop: &api.AgentTraceLoop{Tool: "search\x1b[2J", Repeats: 6, Calls: 1}}
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
		var out any
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
			return
		case r.URL.Path == "/v1/agent-traces":
			out = api.AgentTraceList{Items: []api.AgentTrace{trace}, NextBefore: id}
		case strings.HasSuffix(r.URL.Path, "/content"):
			out = api.AgentTraceSpanContent{Input: "find\x1b[2J it", Error: "timed out"}
		case r.URL.Path == "/v1/agent-traces/"+id:
			out = api.AgentTraceDetail{AgentTrace: trace, Spans: []api.AgentTraceSpan{
				{ID: "a", Name: "invoke triage", Kind: "agent", StartedAt: at, EndedAt: at.Add(3 * time.Second)},
				{ID: "b", ParentID: "a", Name: "chat", Kind: "model", StartedAt: at, EndedAt: at.Add(time.Second), InputTokens: 10, OutputTokens: 5},
				{ID: "c", ParentID: "b", Name: "search", Kind: "tool", Failed: true, ErrorType: "Timeout", StartedAt: at.Add(time.Second), EndedAt: at.Add(2 * time.Second), HasContent: true},
				{ID: "d", ParentID: "e", Name: "loop", Kind: "step", StartedAt: at, EndedAt: at}, {ID: "e", ParentID: "d", Name: "loop", Kind: "step", StartedAt: at, EndedAt: at}}}
		case strings.Contains(r.URL.Path, "/scores"):
			out = api.AgentRunScore{Name: "solved", Value: 0.4}
		case r.URL.Path == "/v1/agent-trace-scoring":
			out = api.AgentTraceScoringList{GradedToday: 3, DailyLimit: 500, Items: []api.AgentTraceScoring{{Agent: "other"}, {Agent: "triage", Integration: "openai", SpentMillicents: 123_000,
				Scoring:         api.AgentScoring{Model: "gpt-5-mini", Sample: 10, MonthlyBudgetMillicents: 500_000, Criteria: []api.AgentScoringCriterion{{Name: "solved"}}},
				AgentGradeCheck: api.AgentGradeCheck{Unchecked: []string{id}, Agreement: []api.AgentGradeAgreement{{Name: "solved", Runs: 9, Near: 7, Furthest: []api.AgentGradePair{{ID: id, Model: 0.9, People: 0.1}}}}}}}}
		case r.URL.Path == "/v1/agent-trace-stats":
			out = api.AgentTraceStatsList{Items: []api.AgentTraceStats{{Agent: "triage", Traces: 7, P50MS: 1500, ModelCalls: 9, EstimatedCostMillicents: 250_000, UnpricedModelCalls: 1,
				Scores: []api.AgentTraceScoreStats{{Name: "solved", Traces: 4, Average: 0.75}}}}, Daily: []api.AgentDayStats{{Day: "2026-12-27", Runs: 6, Succeeded: 3, Failed: 3}}}
		default:
			out = api.AgentTraceSettings{RecordContent: true, Spans: 12, SpansLimit: 300_000, RefusedSpans: 4, ResetsAt: at}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	for _, tc := range []struct {
		args, requests string
		want           []string
	}{
		{"list --agent triage --failed", "GET /v1/agent-traces?agent=triage&failed=true&limit=20", []string{id, "failed", "3s", "15", "0.015", "x6", "--before"}},
		{"list --tool search --min-cost 0.5 --min-duration 2m --since 2026-12-27 --looped --text abc --score-below 0.5 --score solved",
			"GET /v1/agent-traces?limit=20&looped=true&min_cost_millicents=50000&min_duration_ms=120000&q=abc&score=solved&score_below=0.5&since=2026-12-27T00%3A00%3A00Z&tool=search", nil},
		{"list --looped=false", "GET /v1/agent-traces?limit=20&looped=false", nil},
		{"get " + id, "GET /v1/agent-traces/" + id, []string{"agent invoke triage", "  model chat", "10+5 tokens", "    tool  search", "FAILED Timeout", "Estimated cost: USD 0.015, by public list prices", "6 times in a row"}},
		{"get " + id + " --content", "GET /v1/agent-traces/" + id + "|GET /v1/agent-traces/" + id + "/spans/c/content", []string{"in: find", "error: timed out"}},
		{"delete " + id, "DELETE /v1/agent-traces/" + id, []string{"Deleted"}},
		{"stats --days 30", "GET /v1/agent-trace-stats?days=30", []string{"triage", "7", "1.5s", "2.50+", "solved 0.75 (4)", "50%"}},
		{"stats --agent triage", "GET /v1/agent-trace-stats?agent=triage&days=7", []string{"2026-12-27"}},
		{"scoring get triage", "GET /v1/agent-trace-scoring", []string{"gpt-5-mini grades 10% of the traces of triage on solved", "1.23 of", "3 of 500", "model 0.90, people 0.10", "gregale agent score set " + id}},
		{"scoring set triage --integration openai --model m --criterion solved=Was-it=so? --monthly-budget 5",
			`PUT /v1/agent-trace-scoring {"agent":"triage","integration":"openai","scoring":{"model":"m","criteria":[{"name":"solved","rubric":"Was-it=so?"}],"monthly_budget_millicents":500000}}`, []string{"goes to your own model"}},
		{"scoring delete triage", "DELETE /v1/agent-trace-scoring?agent=triage", []string{"its scores stay"}},
		{"settings", "GET /v1/agent-trace-settings", []string{"/v1/agent-traces", "12 of 300000", "4 step(s) were refused"}},
		{"settings --record-content off", `PATCH /v1/agent-trace-settings {"record_content":false}`, nil},
	} {
		requests = nil
		code, out := runAgentRuns(t, append([]string{"agent", "trace"}, strings.Fields(tc.args)...)...)
		if code != 0 || strings.Join(requests, "|") != tc.requests || strings.Contains(out, "\x1b") {
			t.Errorf("%s: exit %d, requests %q\n%q", tc.args, code, requests, out)
		}
		for _, want := range tc.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q in\n%s", tc.args, want, out)
			}
		}
	}
	// A trace's ID in place of a run's scores the trace.
	for args, want := range map[string]string{"list " + id: "GET /v1/agent-traces/" + id + "/scores", "set " + id + " --name solved --value 0.4": "PUT /v1/agent-traces/" + id + `/scores/solved {"value":0.4}`,
		"delete " + id + " --name solved": "DELETE /v1/agent-traces/" + id + "/scores/solved", "list 7f9c2ba4-0000-4000-8000-000000000000": "GET /v1/agent-runs/7f9c2ba4-0000-4000-8000-000000000000/scores"} {
		requests = nil
		if code, out := runAgentRuns(t, append([]string{"agent", "score"}, strings.Fields(args)...)...); code != 0 || strings.Join(requests, "|") != want {
			t.Errorf("score %s: exit %d, requests %q\n%s", args, code, requests, out)
		}
	}
	requests = nil
	for _, args := range []string{"unknown", "list x", "list --limit 101", "get", "delete", "stats --days 91", "settings --record-content maybe", "list --score solved", "list --since soon", "list --min-cost x",
		"scoring", "scoring get a b", "scoring delete", "scoring set triage --integration openai --model m --monthly-budget 5", "scoring set triage --integration openai --model m --criterion solved --monthly-budget 5"} {
		if code, _ := runAgentRuns(t, append([]string{"agent", "trace"}, strings.Fields(args)...)...); code == 0 || len(requests) != 0 {
			t.Errorf("%s: exit %d, requests %q", args, code, requests)
		}
	}
}
