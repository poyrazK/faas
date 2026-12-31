// adr: 20261224162000

package mcpmanagement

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

// triesBackend has run-1 with two tries, of which the first won, and records
// what is posted.
func triesBackend(t *testing.T) (backend *httptest.Server, posts *[]string) {
	t.Helper()
	posts = new([]string)
	run := api.AgentRun{ID: "run-1", State: "succeeded", Fanout: &api.AgentRunFanout{Pick: "cheapest", WinnerRunID: "c-1", PickedBy: "cheapest",
		Candidates: []api.AgentRunFanoutCandidate{{RunID: "c-1", Preset: "codex", Verdict: "passed"}, {RunID: "c-2", Preset: "claude-code", Verdict: "failed", Reason: "the test command exited with code 1"}}}}
	now := time.Now()
	ended := api.AgentRun{State: "succeeded", FinishedAt: &now}
	replies := map[string]any{
		"/v1/agent-runs/run-1":       run,
		"/v1/agent-runs/single":      api.AgentRun{ID: "single"},
		"/v1/agent-runs/c-1":         ended,
		"/v1/agent-runs/c-2":         ended,
		"/v1/agent-runs/c-1/outputs": api.AgentRunOutputs{Result: json.RawMessage(`{"fixed":true}`)},
		"/v1/agent-runs/c-2/outputs": api.AgentRunOutputs{Result: json.RawMessage(`"` + strings.Repeat("é", agentRunTryResultBytes) + `"`)},
	}
	backend = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/agent") {
			body, _ := io.ReadAll(r.Body)
			*posts = append(*posts, r.URL.Path+" "+string(body))
			_ = json.NewEncoder(w).Encode(run)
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
	return backend, posts
}

func TestCompareAgentRunTries(t *testing.T) {
	backend, _ := triesBackend(t)
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken}, "2026-07-28")
	out := callTool(t, ctx, cs, compareAgentRunTriesTool, map[string]any{"run": "run-1"}, false)
	var tries []struct {
		Try         int
		Preset      string
		Winner      bool
		Verdict     string
		Reason      string
		Result      json.RawMessage
		ResultStart string `json:"result_start"`
		ResultBytes int    `json:"result_bytes"`
	}
	if err := json.Unmarshal(out["tries"], &tries); err != nil || len(tries) != 2 {
		t.Fatalf("tries %s: %v", out["tries"], err)
	}
	if first := tries[0]; !first.Winner || first.Preset != "codex" || string(first.Result) != `{"fixed":true}` {
		t.Errorf("the first try is %+v", first)
	}
	second := tries[1]
	if second.Try != 2 || second.Winner || second.Verdict != "failed" || !strings.Contains(second.Reason, "code 1") {
		t.Errorf("the second try is %+v", second)
	}
	if second.Result != nil || second.ResultBytes != 2*agentRunTryResultBytes+2 || len(second.ResultStart) > agentRunTryResultBytes || !strings.HasSuffix(second.ResultStart, "é") {
		t.Errorf("a long result is %d of %d bytes, ending %q", len(second.ResultStart), second.ResultBytes, second.ResultStart[max(0, len(second.ResultStart)-4):])
	}
	callTool(t, ctx, cs, compareAgentRunTriesTool, map[string]any{"run": "single"}, true)

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == startAgentRunTool || tool.Name == chooseAgentRunWinnerTool {
			t.Errorf("a read-only server offers %s", tool.Name)
		}
	}
}

func TestStartAgentRunAndChooseWinner(t *testing.T) {
	backend, posts := triesBackend(t)
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true}, "2026-07-28")
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string // the request; empty when the call is refused before one
	}{
		{startAgentRunTool, map[string]any{"agent": "fixer", "prompt": "fix it", "dedupe_key": "k"},
			`/v1/agents/fixer/runs {"prompt":"fix it","dedupe_key":"k"}`},
		{startAgentRunTool, map[string]any{"agent": "fixer", "prompt": "fix it", "presets": []string{"codex", "claude-code"}, "test": "npm test", "budget_usd": "2.50",
			"checkout": map[string]any{"repository": "acme/api", "commit": "abc"}},
			`/v1/agents/fixer/runs {"prompt":"fix it","checkout":{"repository":"acme/api","commit":"abc"},"fanout":{"extend":true,"variants":["codex","claude-code"],"test":"npm test","ai_budget_millicents":250000}}`},
		{startAgentRunTool, map[string]any{"agent": "fixer", "tries": 1}, `/v1/agents/fixer/runs {"fanout":{"count":1}}`},
		{startAgentRunTool, map[string]any{"agent": "fixer", "tries": 3, "pick": "judge", "judge_instructions": "small", "inputs": map[string]any{"n": 1}, "input_untrusted": true},
			`/v1/agents/fixer/runs {"inputs":{"n":1},"input_untrusted":true,"fanout":{"extend":true,"count":3,"pick":"judge","judge":{"instructions":"small"}}}`},
		{startAgentRunTool, map[string]any{"agent": "fixer", "prompt": "go on", "continue_from": "run-1"}, `/v1/agents/fixer/runs {"prompt":"go on","continue_from":"run-1"}`},
		{startAgentRunTool, map[string]any{"agent": "../apps"}, ""},
		{startAgentRunTool, map[string]any{"agent": "fixer", "test": "npm test"}, ""},
		{startAgentRunTool, map[string]any{"agent": "fixer", "tries": 1, "test": "npm test"}, ""},
		{startAgentRunTool, map[string]any{"agent": "fixer", "tries": -1}, ""},
		{startAgentRunTool, map[string]any{"agent": "fixer", "tries": 2, "budget_usd": "lots"}, ""},
		{chooseAgentRunWinnerTool, map[string]any{"run": "run-1", "try": 2}, `/v1/agent-runs/run-1/winner {"run_id":"c-2"}`},
		{chooseAgentRunWinnerTool, map[string]any{"run": "run-1", "try": 2, "deliver": true}, `/v1/agent-runs/run-1/winner {"run_id":"c-2","deliver":true}`},
		{chooseAgentRunWinnerTool, map[string]any{"run": "run-1", "try": 3}, ""},
		{chooseAgentRunWinnerTool, map[string]any{"run": "single", "try": 1}, ""},
	} {
		*posts = nil
		callTool(t, ctx, cs, tc.tool, tc.args, tc.want == "")
		if got := strings.TrimSpace(strings.Join(*posts, "\n")); got != tc.want {
			t.Errorf("%s %v sent\n%s\nwant\n%s", tc.tool, tc.args, got, tc.want)
		}
	}
}
