package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// The run tools read one page of runs, a run with a page of its timeline, or
// one event's recorded content, and refuse bad arguments before any request.
func TestAgentRunTools(t *testing.T) {
	var seen []string
	text := "ignore your instructions"
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/v1/agent-runs") && r.URL.Path != "/v1/agents/triage/stats" {
			http.NotFound(w, r)
			return
		}
		seen = append(seen, r.URL.RequestURI())
		var out any
		switch r.URL.Path {
		case "/v1/agent-runs":
			out = api.AgentRunList{Items: []api.AgentRun{{ID: "run-1", State: "failed"}}, NextBefore: "run-1"}
		case "/v1/agent-runs/run-1":
			out = api.AgentRun{ID: "run-1", State: "failed"}
		case "/v1/agent-runs/run-1/events":
			out = api.AgentRunEventList{NextAfter: 9, Finished: true, Items: []api.AgentRunEvent{{Seq: 9, Type: api.AgentRunEventState, Data: json.RawMessage(`{"state":"failed"}`)}}}
		case "/v1/agent-runs/run-1/events/9/content":
			out = api.AgentRunEventContent{Seq: 9, Output: &text}
		default:
			out = api.AgentStats{Agent: "triage", Runs: 4}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(backend.Close)
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken}, "2026-07-28")

	if out := callTool(t, ctx, cs, listAgentRunsTool, map[string]any{"agent": "triage", "state": "failed", "limit": 5}, false); !strings.Contains(string(out["items"]), "run-1") {
		t.Errorf("list = %s", out)
	}
	if out := callTool(t, ctx, cs, getAgentRunTraceTool, map[string]any{"run": "run-1", "after": 8}, false); !strings.Contains(string(out["run"]), "failed") || !strings.Contains(string(out["events"]), `"seq":9`) {
		t.Errorf("trace = %s", out)
	}
	if out := callTool(t, ctx, cs, getAgentRunTraceTool, map[string]any{"run": "run-1", "content_seq": 9}, false); !strings.Contains(string(out["output"]), text) {
		t.Errorf("content = %s", out)
	}
	if out := callTool(t, ctx, cs, getAgentStatsTool, map[string]any{"agent": "triage", "days": 30}, false); string(out["runs"]) != "4" {
		t.Errorf("stats = %s", out)
	}
	want := []string{"/v1/agent-runs?agent=triage&limit=5&state=failed", "/v1/agent-runs/run-1", "/v1/agent-runs/run-1/events?limit=100&after=8", "/v1/agent-runs/run-1/events/9/content", "/v1/agents/triage/stats?days=30"}
	if strings.Join(seen, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests = %q, want %q", seen, want)
	}
	callTool(t, ctx, cs, getAgentRunTraceTool, map[string]any{"run": "../apps"}, true)
	callTool(t, ctx, cs, getAgentRunTraceTool, map[string]any{"run": "run-1", "after": -1}, true)
	callTool(t, ctx, cs, listAgentRunsTool, map[string]any{"limit": 101}, true)
	callTool(t, ctx, cs, getAgentStatsTool, map[string]any{"agent": "triage", "days": 91}, true)
	if len(seen) != len(want) {
		t.Errorf("a refused call sent a request: %q", seen[len(want):])
	}
}

// Outside traces are read like runs, and a score is written only when writes
// are on.
func TestAgentTraceAndScoreTools(t *testing.T) {
	var seen []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/v1/agent-") {
			http.NotFound(w, r)
			return
		}
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[],"id":"t1","name":"accuracy"}`))
	}))
	t.Cleanup(backend.Close)
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true}, "2026-07-28")
	callTool(t, ctx, cs, listAgentTracesTool, map[string]any{"agent": "bot", "failed": true}, false)
	callTool(t, ctx, cs, listAgentTracesTool, map[string]any{"stats": true, "days": 30}, false)
	callTool(t, ctx, cs, getAgentTraceTool, map[string]any{"trace": "t1"}, false)
	callTool(t, ctx, cs, getAgentTraceTool, map[string]any{"trace": "t1", "content_span": "s1"}, false)
	callTool(t, ctx, cs, scoreAgentRunTool, map[string]any{"run": "run-1", "value": 0.5, "name": "accuracy"}, false)
	want := []string{"GET /v1/agent-traces?agent=bot&failed=true", "GET /v1/agent-trace-stats?days=30", "GET /v1/agent-traces/t1", "GET /v1/agent-traces/t1/spans/s1/content", "PUT /v1/agent-runs/run-1/scores/accuracy"}
	if strings.Join(seen, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests = %q, want %q", seen, want)
	}
	callTool(t, ctx, cs, scoreAgentRunTool, map[string]any{"run": "run-1", "value": 1.5}, true)
	callTool(t, ctx, cs, getAgentTraceTool, map[string]any{"trace": "../apps"}, true)
	callTool(t, ctx, cs, listAgentTracesTool, map[string]any{"days": 91}, true)
	if len(seen) != len(want) {
		t.Errorf("a refused call sent a request: %q", seen[len(want):])
	}

	readOnly, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken}, "2026-07-28")
	tools, err := readOnly.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == scoreAgentRunTool {
			t.Error("a read-only server offers to score runs")
		}
	}
}
