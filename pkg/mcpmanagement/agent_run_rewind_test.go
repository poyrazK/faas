// adr: 20261224211500

package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// rewindBackend has run-1, which failed after a tool did, and run-2, which
// went back in it. Their results are result.
func rewindBackend(t *testing.T, result string) *httptest.Server {
	t.Helper()
	at := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	event := func(seq int64, kind, data string) api.AgentRunEvent {
		return api.AgentRunEvent{Seq: seq, Type: kind, At: at.Add(time.Duration(seq) * time.Minute), Data: json.RawMessage(data)}
	}
	events := []api.AgentRunEvent{event(1, "model_call", `{"step":1,"step_ms":1}`), event(2, "tool_finished", `{"tool":"web_fetch","status":"ok"}`),
		event(3, "model_call", `{"step":2,"step_ms":1}`)}
	for i := range int64(agentRunNotUndone + 1) {
		events = append(events, event(4+i, "tool_finished", `{"tool":"github.comment","status":"failed"}`))
	}
	step := 2
	replies := map[string]any{
		"/v1/agent-runs/run-1":         api.AgentRun{ID: "run-1", Agent: "fixer", State: "failed", StartedAt: &at, FinishedAt: &at, Checkpoints: &api.AgentRunCheckpoints{Steps: []int{0, 1, 2}}},
		"/v1/agent-runs/run-2":         api.AgentRun{ID: "run-2", Agent: "fixer", State: "succeeded", ContinuedFrom: "run-1", ContinuedFromStep: &step, StartedAt: &at, FinishedAt: &at},
		"/v1/agent-runs/run-1/outputs": api.AgentRunOutputs{Result: json.RawMessage(`{"n":0}`)},
		"/v1/agent-runs/run-2/outputs": api.AgentRunOutputs{Result: json.RawMessage(result)},
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/agent-runs/run-1/events" {
			page := events
			if r.URL.Query().Get("after") != "0" {
				page = nil
			}
			_ = json.NewEncoder(w).Encode(api.AgentRunEventList{Items: page, NextAfter: int64(len(events)), Finished: true})
			return
		}
		reply, ok := replies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(backend.Close)
	return backend
}

func TestListAgentRunSteps(t *testing.T) {
	backend := rewindBackend(t, `{}`)
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken}, "2026-07-28")
	out := callTool(t, ctx, cs, listAgentRunStepsTool, map[string]any{"run": "run-1", "step": 1}, false)
	var suggested struct {
		Step         int
		Reason, Tool string
	}
	if err := json.Unmarshal(out["suggested"], &suggested); err != nil || suggested.Step != 2 || suggested.Reason != "tool_failed" || suggested.Tool != "github.comment" {
		t.Errorf("suggested %s: %v", out["suggested"], err)
	}
	var steps []struct {
		Step  int
		Tools []string
	}
	if err := json.Unmarshal(out["steps"], &steps); err != nil || len(steps) != 3 || len(steps[1].Tools) != 1 || len(steps[2].Tools) != agentRunStepTools {
		t.Errorf("steps %s: %v", out["steps"], err)
	}
	var undone agentRunNotUndoneCalls
	if err := json.Unmarshal(out["not_undone"], &undone); err != nil || len(undone.Calls) != agentRunNotUndone || undone.More != 2 || undone.Calls[0].Tool != "web_fetch" || undone.Incomplete {
		t.Errorf("not undone %s: %v", out["not_undone"], err)
	}
	if out := callTool(t, ctx, cs, listAgentRunStepsTool, map[string]any{"run": "run-1"}, false); out["not_undone"] != nil {
		t.Errorf("not_undone without a step: %s", out["not_undone"])
	}
	callTool(t, ctx, cs, listAgentRunStepsTool, map[string]any{"run": "run-1", "step": -1}, true)
	callTool(t, ctx, cs, listAgentRunStepsTool, map[string]any{"run": "../apps"}, true)
}

func TestCompareAgentRuns(t *testing.T) {
	var long strings.Builder
	long.WriteString(`{"n":1`)
	for i := range 2 * agentRunsNames {
		fmt.Fprintf(&long, `,"k%d":"%s"`, i, strings.Repeat("é", agentRunsValueBytes))
	}
	backend := rewindBackend(t, long.String()+"}")
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken}, "2026-07-28")
	out := callTool(t, ctx, cs, compareAgentRunsTool, map[string]any{"run": "run-2"}, false)
	var result []struct{ Pointer string }
	var more int
	if json.Unmarshal(out["result"], &result) != nil || json.Unmarshal(out["more_result"], &more) != nil || len(result) == 0 || len(result)+more != 2*agentRunsNames+1 {
		t.Errorf("%d values and %d more", len(result), more)
	}
	if string(out["from_step"]) != "2" || out["before_from_step"] == nil {
		t.Errorf("from step %s: %s", out["from_step"], out["before_from_step"])
	}
	callTool(t, ctx, cs, compareAgentRunsTool, map[string]any{"run": "run-1", "with": "run-2"}, false)
	callTool(t, ctx, cs, compareAgentRunsTool, map[string]any{"run": "run-1"}, true)
	callTool(t, ctx, cs, compareAgentRunsTool, map[string]any{"run": "run-2", "with": "../apps"}, true)
}

// A long run's steps still fit a result.
func TestListAgentRunStepsFits(t *testing.T) {
	at := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	run := api.AgentRun{ID: "run-1", State: "succeeded", FinishedAt: &at, Checkpoints: &api.AgentRunCheckpoints{}}
	var events []api.AgentRunEvent
	for i := range api.AgentRunCheckpointsMax {
		run.Checkpoints.Steps = append(run.Checkpoints.Steps, i+1)
		events = append(events, api.AgentRunEvent{Type: "model_call", At: at, Data: json.RawMessage(fmt.Sprintf(`{"step":%d,"step_ms":1,"model":"claude-sonnet"}`, i+1))})
		for range agentRunStepTools {
			events = append(events, api.AgentRunEvent{Type: "tool_finished", At: at.Add(time.Second), Data: json.RawMessage(`{"tool":"github.create_or_update_file_contents"}`)})
		}
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var reply any = run
		if strings.HasSuffix(r.URL.Path, "/events") {
			list := api.AgentRunEventList{NextAfter: 1, Finished: true}
			if r.URL.Query().Get("after") == "0" {
				list.Items = events
			}
			reply = list
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(backend.Close)
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken}, "2026-07-28")
	out := callTool(t, ctx, cs, listAgentRunStepsTool, map[string]any{"run": "run-1"}, false)
	var steps []struct{ Tools []string }
	if err := json.Unmarshal(out["steps"], &steps); err != nil || len(steps) != api.AgentRunCheckpointsMax || string(out["tools_cut"]) != "true" {
		t.Errorf("%d steps, tools_cut %s: %v", len(steps), out["tools_cut"], err)
	}
}
