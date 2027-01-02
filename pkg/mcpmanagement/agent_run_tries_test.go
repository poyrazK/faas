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
			*posts = append(*posts, strings.TrimSpace(r.URL.Path+" "+string(body)+" "+keyOf(r)))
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

// keyOf is the request's key when the tool's caller chose it.
func keyOf(r *http.Request) string {
	if key := r.Header.Get("Idempotency-Key"); strings.HasPrefix(key, "mcp-") {
		return key
	}
	return ""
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
		{startAgentRunTool, map[string]any{"agent": "fixer", "prompt": "go on", "continue_from": "run-1", "from_step": 0},
			`/v1/agents/fixer/runs {"prompt":"go on","continue_from":"run-1","from_step":0}`},
		{startAgentRunTool, map[string]any{"agent": "fixer", "prompt": "go on", "from_step": 2}, ""},
		{startAgentRunTool, map[string]any{"agent": "fixer", "prompt": "go on", "continue_from": "run-1", "from_step": -1}, ""},
		{startAgentRunTool, map[string]any{"agent": "fixer", "tries": 2, "pick": "escalate", "retry": "fresh"},
			`/v1/agents/fixer/runs {"fanout":{"extend":true,"count":2,"pick":"escalate","retry":"fresh"}}`},
		{startAgentRunTool, map[string]any{"agent": "fixer", "retry": "fresh"}, ""},
		// Integers over 2^53 keep every digit.
		{startAgentRunTool, map[string]any{"agent": "fixer", "tries": 2, "inputs": map[string]any{"order": int64(9007199254740993)},
			"checks": []map[string]any{{"pointer": "/order", "equals": int64(9007199254740993)}}},
			`/v1/agents/fixer/runs {"inputs":{"order":9007199254740993},"fanout":{"extend":true,"count":2,"checks":[{"pointer":"/order","equals":9007199254740993}]}}`},
		{startAgentRunTool, map[string]any{"agent": "../apps"}, ""},
		{startAgentRunTool, map[string]any{"agent": "fixer", "test": "npm test"}, ""},
		{startAgentRunTool, map[string]any{"agent": "fixer", "tries": 1, "test": "npm test"}, ""},
		{startAgentRunTool, map[string]any{"agent": "fixer", "tries": -1}, ""},
		{startAgentRunTool, map[string]any{"agent": "fixer", "tries": 2, "budget_usd": "lots"}, ""},
		{chooseAgentRunWinnerTool, map[string]any{"run": "run-1", "try": 2}, `/v1/agent-runs/run-1/winner {"run_id":"c-2"}`},
		{chooseAgentRunWinnerTool, map[string]any{"run": "run-1", "try": 2, "deliver": true, "dedupe_key": "k1"}, `/v1/agent-runs/run-1/winner {"run_id":"c-2","deliver":true} mcp-agent-winner-k1`},
		{chooseAgentRunWinnerTool, map[string]any{"run": "run-1", "try": 2, "deliver": true}, ""},
		{chooseAgentRunWinnerTool, map[string]any{"run": "run-1", "try": 2, "dedupe_key": strings.Repeat("k", agentRunWinnerKeyBytes+1)}, ""},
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

// A run spends the whole account's money, so a connection to part of it cannot
// start one or act on its tries.
func TestAgentRunTriesNeedTheWholeAccount(t *testing.T) {
	for name, opts := range map[string]Options{
		"some apps":            {AllowedApps: map[string]string{"blog": "app-1"}},
		"read-only by default": {Environments: &EnvironmentConsent{}},
	} {
		backend, posts := triesBackend(t)
		opts.APIBase, opts.Token, opts.AllowWrites = backend.URL, testToken, true
		cs, ctx := connectConfiguredTestServer(t, backend, opts, "2026-07-28")
		callTool(t, ctx, cs, startAgentRunTool, map[string]any{"agent": "fixer", "prompt": "fix it"}, true)
		callTool(t, ctx, cs, chooseAgentRunWinnerTool, map[string]any{"run": "run-1", "try": 2}, true)
		if len(*posts) != 0 {
			t.Errorf("%s: sent %v", name, *posts)
		}
	}
}

// Eight tries with long results and many changes still fit one answer.
func TestCompareManyLongTriesFits(t *testing.T) {
	long, _ := json.Marshal(map[string]string{"text": strings.Repeat("\"<\n", 20<<10)})
	changes := `{"files":[` + strings.TrimSuffix(strings.Repeat(`{"path":"`+strings.Repeat("p", 200)+`"},`, 300), ",") + `]}`
	run := api.AgentRun{ID: "run-1", State: "succeeded", Fanout: &api.AgentRunFanout{}}
	for range 8 {
		run.Fanout.Candidates = append(run.Fanout.Candidates, api.AgentRunFanoutCandidate{RunID: "c-1", Verdict: "passed"})
	}
	now := time.Now()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/agent-runs/run-1":
			_ = json.NewEncoder(w).Encode(run)
		case "/v1/agent-runs/c-1":
			_ = json.NewEncoder(w).Encode(api.AgentRun{FinishedAt: &now})
		case "/v1/agent-runs/c-1/outputs":
			_ = json.NewEncoder(w).Encode(api.AgentRunOutputs{Result: long, Files: []api.AgentOutputFile{{Name: api.AgentRepositoryChangesFile}}})
		default:
			_, _ = io.WriteString(w, changes)
		}
	}))
	t.Cleanup(backend.Close)
	cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken}, "2026-07-28")
	out := callTool(t, ctx, cs, compareAgentRunTriesTool, map[string]any{"run": "run-1"}, false)
	var tries []struct {
		ResultStart string            `json:"result_start"`
		ResultBytes int               `json:"result_bytes"`
		Changes     []json.RawMessage `json:"changes"`
		MoreChanges int               `json:"more_changes"`
	}
	if err := json.Unmarshal(out["tries"], &tries); err != nil || len(tries) != 8 {
		t.Fatalf("%d tries: %v", len(tries), err)
	}
	for _, try := range tries {
		if try.ResultStart == "" || try.ResultBytes <= agentRunTryResultBytes || len(try.Changes) == 0 || len(try.Changes)+try.MoreChanges != 300 {
			t.Errorf("a try has %d of %d bytes and %d + %d changes", len(try.ResultStart), try.ResultBytes, len(try.Changes), try.MoreChanges)
		}
	}
}
