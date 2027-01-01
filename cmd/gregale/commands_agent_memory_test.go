package main_test

// adr: 20261224201500

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// runAgentCLI runs one command against handler and returns what it printed.
func runAgentCLI(t *testing.T, handler http.HandlerFunc, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	defer srv.Close()
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	errs, restoreErr := main.CaptureStderr(t)
	out, restoreOut := main.CaptureStdout(t)
	code = main.Run(args)
	restoreOut()
	restoreErr()
	return code, out.String(), errs.String()
}

func TestAgentMemoryCommands(t *testing.T) {
	fact := api.AgentRunMemory{ID: "m1", State: api.AgentMemoryPending, RunID: "r1", Text: "Ships from Rotterdam\x1b[2J\nnow"}
	active := fact
	active.State = api.AgentMemoryActive
	for _, tc := range []struct {
		name   string
		args   []string
		answer any
		code   int
		asked  string
		want   []string
	}{
		{"list", []string{"list", "triage", "--state", "pending", "--tenant", "none", "--limit", "1"}, api.AgentRunMemoryList{Items: []api.AgentRunMemory{fact}, NextAfter: "c1"}, 0,
			"GET /v1/agents/triage/memories?limit=1&state=pending&tenant=none ", []string{"Ships from Rotterdam", "memory accept triage", "--after c1"}},
		{"none", []string{"list", "triage"}, api.AgentRunMemoryList{}, 0, "GET /v1/agents/triage/memories ", []string{"remembers nothing"}},
		{"accept", []string{"accept", "triage", "m1"}, active, 0, `PATCH /v1/agents/triage/memories/m1 {"state":"active"}`, []string{"m1 is active"}},
		{"update", []string{"update", "triage", "m1", "--text", "Ships from Breda"}, active, 0, `PATCH /v1/agents/triage/memories/m1 {"text":"Ships from Breda"}`, nil},
		{"delete", []string{"delete", "triage", "m1"}, nil, 0, "DELETE /v1/agents/triage/memories/m1 ", []string{"forgot fact m1"}},
		{"clear", []string{"clear", "triage", "--tenant", "none", "--yes"}, api.DeletedAgentRunMemories{Deleted: 3}, 0, "DELETE /v1/agents/triage/memories?tenant=none ", []string{"forgot 3 facts"}},
		{"update without text", []string{"update", "triage", "m1"}, nil, 1, "", nil},
		{"clear without a tenant", []string{"clear", "triage", "--yes"}, nil, 1, "", nil},
		{"no agent", []string{"list"}, nil, 1, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked := ""
			code, stdout, stderr := runAgentCLI(t, func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				asked = r.Method + " " + r.URL.RequestURI() + " " + strings.TrimSpace(string(body))
				if tc.answer == nil {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(tc.answer)
			}, append([]string{"agent", "memory"}, tc.args...)...)
			if code != tc.code || asked != tc.asked || strings.Contains(stdout, "\x1b") {
				t.Fatalf("exit %d, asked %q\n%s%s", code, asked, stdout, stderr)
			}
			for _, want := range tc.want {
				if !strings.Contains(stdout, want) {
					t.Errorf("stdout lacks %q:\n%s", want, stdout)
				}
			}
		})
	}
}

const ruledAgentYAML = `agents_only: true
agents:
  - name: support
    harness: { preset: codex }
    prompt: prompt.md
    caller_tools:
      - { name: refund, description: Refunds an order., trusted: true }
    tool_rules:
      - { tool: refund, when: [{ argument: amount, op: at_most, value: 50 }], mode: allow }
      - { tool: refund, when: [{ argument: amount, op: more_than, value: 500 }], mode: deny, reason: over 500 }
    tool_limits:
      - { tool: refund, sum: { argument: amount, max: 100 } }
`

func ruledAgentDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"gregale.yaml": ruledAgentYAML, "prompt.md": "Help."} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// adr: 20261228090000 — one call is checked without a server.
func TestAgentRuleCheckOneCall(t *testing.T) {
	dir := ruledAgentDir(t)
	for _, tc := range []struct {
		name string
		args []string
		code int
		want string
	}{
		{"small", []string{"--tool", "refund", "--args", `{"amount":20}`}, 0, "runs alone"},
		{"tainted", []string{"--tool", "refund", "--args", `{"amount":20}`, "--tainted"}, 0, "waits for approval"},
		{"large", []string{"--tool", "refund", "--args", `{"amount":501}`}, 0, "refused (over 500"},
		{"over the sum", []string{"--tool", "refund", "--args", `{"amount":200}`}, 0, "refused"},
		{"cannot be checked", []string{"--tool", "refund", "--args", `{"total":20}`}, 0, "waits for approval"},
		{"not JSON", []string{"--tool", "refund", "--args", `{`}, 1, ""},
		{"nothing to check", nil, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runAgentCLI(t, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("asked %s", r.URL) },
				append([]string{"agent", "rule", "check", "support", "--path", dir}, tc.args...)...)
			if code != tc.code || !strings.Contains(stdout, tc.want) {
				t.Fatalf("exit %d, want %q:\n%s%s", code, tc.want, stdout, stderr)
			}
		})
	}
}

// Recorded calls are replayed in order, so the limit counts them, and a call
// whose arguments were not recorded is unknown.
func TestAgentRuleCheckPastRun(t *testing.T) {
	inputs := map[string]string{"/v1/agent-runs/r1/events/1/content": `{"amount":50}`, "/v1/agent-runs/r1/events/2/content": `{"amount":45}`, "/v1/agent-runs/r1/events/3/content": `{"amount":10}`}
	started := api.AgentRun{ID: "r1"}
	serve := func(w http.ResponseWriter, r *http.Request) {
		var out any
		if input, ok := inputs[r.URL.Path]; ok {
			out = api.AgentRunEventContent{Input: &input}
		} else if r.URL.Path == "/v1/agent-runs/r1" {
			out = started
		} else {
			list := api.AgentRunEventList{Finished: true, NextAfter: 4}
			for seq := int64(1); seq <= 4; seq++ {
				list.Items = append(list.Items, api.AgentRunEvent{Seq: seq, Type: api.AgentRunEventToolStarted, Data: json.RawMessage(`{"tool":"refund"}`), HasContent: inputs[fmt.Sprintf("/v1/agent-runs/r1/events/%d/content", seq)] != ""})
			}
			out = list
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
	check := func(want string) {
		t.Helper()
		code, stdout, stderr := runAgentCLI(t, serve, "agent", "rule", "check", "support", "--path", ruledAgentDir(t), "--run", "r1")
		if code != 0 || !strings.Contains(stdout, want) {
			t.Fatalf("exit %d, want %q:\n%s%s", code, want, stdout, stderr)
		}
	}
	check("4 recorded calls of 1 runs: 2 run alone, 0 wait for approval, 1 refused, 1 that the recording cannot tell")
	// Without the first call's amount, the total of the later ones is open.
	delete(inputs, "/v1/agent-runs/r1/events/1/content")
	inputs["/v1/agent-runs/r1/events/3/content"] = `{"amount":600}`
	check("4 recorded calls of 1 runs: 0 run alone, 0 wait for approval, 1 refused, 3 that the recording cannot tell")
	// A run that started with an outsider's text is tainted before its first call.
	inputs["/v1/agent-runs/r1/events/1/content"], inputs["/v1/agent-runs/r1/events/3/content"] = `{"amount":50}`, `{"amount":10}`
	started.InputUntrusted = true
	check("4 recorded calls of 1 runs: 0 run alone, 2 wait for approval, 1 refused, 1 that the recording cannot tell")
}
