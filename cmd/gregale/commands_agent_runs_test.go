package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// serveAgentRuns answers the run routes for one finished run whose timeline
// spans two pages, and counts the requests by path and query.
func serveAgentRuns(t *testing.T) map[string]int {
	t.Helper()
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	started, finished := at.Add(time.Second), at.Add(63500*time.Millisecond)
	run := api.AgentRun{ID: "7f9c2ba4-0000-4000-8000-000000000001", Agent: "triage", AgentVersion: 3, Trigger: "api", State: "failed", Attempt: 1, QueuedAt: at, StartedAt: &started, FinishedAt: &finished,
		Outcome: &api.AgentRunOutcome{Code: "harness_failed", Message: "exit 1\x1b[31m"},
		Usage:   &api.AgentRunUsage{ModelSpendMillicents: 150_000, ModelBudgetMillicents: 1_000_000, ModelCalls: 2, ToolCalls: 1}}
	answer := "I will search\x1b]52;c;evil\x07\nthen fix it\n"
	seen := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen[r.URL.RequestURI()]++
		var out any
		switch r.URL.Path {
		case "/v1/agent-runs":
			out = api.AgentRunList{Items: []api.AgentRun{run}, NextBefore: "7f9c2ba4-0000-4000-8000-000000000001"}
		case "/v1/agent-runs/7f9c2ba4-0000-4000-8000-000000000001":
			out = run
		case "/v1/agent-runs/7f9c2ba4-0000-4000-8000-000000000001/events":
			if r.URL.Query().Get("after") == "0" {
				out = api.AgentRunEventList{NextAfter: 2, Items: []api.AgentRunEvent{
					{Seq: 1, Type: api.AgentRunEventState, At: at, Data: json.RawMessage(`{"state":"queued"}`)},
					{Seq: 2, Type: api.AgentRunEventModelCall, At: at, HasContent: true,
						Data: json.RawMessage(`{"model":"claude","outcome":"ok","input_tokens":10,"output_tokens":5,"cost_millicents":150000,"duration_ms":900,"tool_calls":[{"id":"t1","name":"Bash"},{"id":"t2","name":"Edit"}]}`)}}}
			} else {
				out = api.AgentRunEventList{NextAfter: 6, Finished: true, Dropped: 7, Items: []api.AgentRunEvent{
					{Seq: 3, Type: api.AgentRunEventToolFinished, At: at, HasContent: true, Data: json.RawMessage(`{"tool":"web_fetch","status":"ok","duration_ms":12}`)},
					{Seq: 5, Type: api.AgentRunEventModelCall, At: at.Add(5 * time.Second),
						Data: json.RawMessage(`{"model":"claude","outcome":"ok","cached":true,"duration_ms":1000,"tool_results":[{"id":"t1"},{"id":"t2","error":true},{"id":"unknown"}]}`)},
					{Seq: 5, Type: api.AgentRunEventLoopDetected, At: at.Add(5 * time.Second), Data: json.RawMessage(`{"tool":"Bash","calls":2,"repeats":20,"stopped":true}`)},
					{Seq: 6, Type: api.AgentRunEventState, At: finished, Data: json.RawMessage(`{"state":"failed"}`)}}}
			}
		case "/v1/agent-runs/7f9c2ba4-0000-4000-8000-000000000001/events/2/content":
			out = api.AgentRunEventContent{Seq: 2, Type: api.AgentRunEventModelCall, Output: &answer, OutputTruncated: true}
		case "/v1/account/traces/7f9c2ba4000040008000000000000001":
			out = api.AccountTraceLookupResponse{TraceID: "7f9c2ba4000040008000000000000001", Matches: []api.AccountTraceMatch{{App: "shop",
				Request: api.DebugTelemetryRequestItem{Method: "GET", Route: "/orders\x1b[31m", Status: 200, LatencyMS: 35}}},
				AgentRuns: []api.AccountTraceAgentRun{{ID: run.ID, Agent: "triage", AgentVersion: 3, State: "failed", Relation: api.AccountTraceAgentRunOwn, QueuedAt: at}}}
		default: // event 3's content has expired
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotFound)
			out = api.Problem{Status: http.StatusNotFound, Code: "not_found", Title: "Not found"}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	return seen
}

func runAgentRuns(t *testing.T, args ...string) (int, string) {
	t.Helper()
	main.ResetJSONOut(t)
	stdout, restore := main.CaptureStdout(t)
	code := main.Run(args)
	restore()
	return code, stdout.String()
}

func TestAgentRunReads(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		want     []string
		not      []string
		requests []string
	}{
		{name: "list", args: []string{"agent", "run", "list", "--agent", "triage", "--state", "failed", "--limit", "5"},
			want:     []string{"7f9c2ba4-0000-4000-8000-000000000001", "triage", "harness_failed", "1m2.5s", "--before 7f9c2ba4-0000-4000-8000-000000000001"},
			requests: []string{"/v1/agent-runs?agent=triage&limit=5&state=failed"}},
		{name: "list without filters", args: []string{"agents", "runs", "list"}, requests: []string{"/v1/agent-runs"}},
		{name: "get", args: []string{"agent", "run", "get", "7f9c2ba4-0000-4000-8000-000000000001"},
			want: []string{"triage version 3", "harness_failed exit 1", "USD 1.50 of USD 10.00", "agent run trace 7f9c2ba4-0000-4000-8000-000000000001"}, not: []string{"\x1b"}},
		{name: "trace reads every page", args: []string{"agent", "run", "trace", "7f9c2ba4-0000-4000-8000-000000000001"},
			want:     []string{"queued", "model claude ok: 10 in, 5 out, USD 1.50 (900 ms)", "harness tool Bash ran (at most 4000 ms)", "harness tool Edit failed", "loop: the same 2 tool calls, the last one to Bash, 20 times in a row; loop_limit stopped the run", "from the response cache", "tool web_fetch ok (12 ms)", "7 event(s) are missing", "harness_failed", "Requests to your apps:", "HTTP 200  35 ms", "gregale debug trace 7f9c2ba4000040008000000000000001"},
			not:      []string{"I will search", "has not ended", "\x1b"},
			requests: []string{"/v1/agent-runs/7f9c2ba4-0000-4000-8000-000000000001/events?limit=100&after=0", "/v1/agent-runs/7f9c2ba4-0000-4000-8000-000000000001/events?limit=100&after=2"}},
		{name: "the run's trace names it", args: []string{"debug", "trace", "7f9c2ba4000040008000000000000001"},
			want: []string{"AGENT RUNS", "triage@3", "this trace is the run's own", "gregale agent run trace 7f9c2ba4-0000-4000-8000-000000000001"}},
		{name: "trace with content", args: []string{"agent", "run", "trace", "7f9c2ba4-0000-4000-8000-000000000001", "--content"},
			want: []string{"out | I will search", "then fix it", "(shortened)"}, not: []string{"\x1b", "\x07", "No recorded content"}},
		{name: "follow stops at the end", args: []string{"agent", "run", "trace", "7f9c2ba4-0000-4000-8000-000000000001", "--follow"}, want: []string{"tool web_fetch"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seen := serveAgentRuns(t)
			code, out := runAgentRuns(t, tc.args...)
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
			for _, not := range tc.not {
				if strings.Contains(out, not) {
					t.Errorf("output has %q:\n%q", not, out)
				}
			}
			for _, path := range tc.requests {
				if seen[path] != 1 {
					t.Errorf("%s was requested %d times, want 1: %v", path, seen[path], seen)
				}
			}
		})
	}
}

func TestAgentRunTraceJSON(t *testing.T) {
	serveAgentRuns(t)
	code, out := runAgentRuns(t, "agent", "run", "trace", "7f9c2ba4-0000-4000-8000-000000000001", "--content", "--json")
	var trace struct {
		Run      api.AgentRun                       `json:"run"`
		Events   []api.AgentRunEvent                `json:"events"`
		Contents map[int64]api.AgentRunEventContent `json:"contents"`
		Dropped  int64                              `json:"dropped"`
		Finished bool                               `json:"finished"`
	}
	if err := json.Unmarshal([]byte(out), &trace); code != 0 || err != nil {
		t.Fatalf("exit %d, %v:\n%s", code, err, out)
	}
	if trace.Run.ID != "7f9c2ba4-0000-4000-8000-000000000001" || len(trace.Events) != 5 || trace.Dropped != 7 || !trace.Finished || len(trace.Contents) != 1 || trace.Contents[2].Output == nil {
		t.Fatalf("trace = %+v", trace)
	}
}

func TestAgentRunTraceOTLP(t *testing.T) {
	serveAgentRuns(t)
	const id = "7f9c2ba4-0000-4000-8000-000000000001"
	code, out := runAgentRuns(t, "agent", "run", "trace", id, "--otlp")
	if code != 0 || !json.Valid([]byte(out)) {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, want := range []string{`"traceId":"7f9c2ba4000040008000000000000001"`, `"name":"invoke_agent triage"`, `"name":"execute_tool Bash"`} {
		if !strings.Contains(out, want) {
			t.Errorf("trace lacks %s:\n%s", want, out)
		}
	}
	if code, _ := runAgentRuns(t, "agent", "run", "trace", id, "--otlp", "--content"); code == 0 {
		t.Error("--otlp accepted --content, which it cannot export")
	}
}
