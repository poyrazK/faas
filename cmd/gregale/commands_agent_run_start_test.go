// adr: 20261224162000
package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentRunStart(t *testing.T) {
	var got api.CreateAgentRunRequest
	streams := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/agents/fixer/runs":
			_ = json.NewDecoder(r.Body).Decode(&got)
			_ = json.NewEncoder(w).Encode(api.AgentRun{ID: "run-1", State: "running"})
		case "GET /v1/agents/fixer":
			_, _ = w.Write([]byte(`{"name":"fixer","version":{"version":2,"fanout":{"count":2,"checks":[{"pointer":"/ok","exists":true}],"judge":{"preset":"codex"},"pick":"judge"}}}`))
		case "GET /v1/agent-runs/run-1/events":
			// A run that fans out is silent, and the server ends long streams.
			if streams++; streams < 8 {
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: end\ndata: {}\n\n"))
		case "GET /v1/agent-runs/run-1":
			_ = json.NewEncoder(w).Encode(api.AgentRun{ID: "run-1", Agent: "fixer", AgentVersion: 2, State: "succeeded", Fanout: &api.AgentRunFanout{
				Pick: "judge", WinnerRunID: "c-2", PickedBy: "judge", Reason: "smaller\x1b[2J", Candidates: []api.AgentRunFanoutCandidate{
					{RunID: "c-1", Preset: "codex", State: "succeeded", Verdict: "failed", Reason: "the test command exited with code 1", ModelSpendMillicents: 50_000},
					{RunID: "c-2", Preset: "claude-code", State: "succeeded", Verdict: "passed"}}}})
		case "GET /v1/agent-runs/run-1/outputs":
			_ = json.NewEncoder(w).Encode(api.AgentRunOutputs{Result: json.RawMessage(`{"fixed":true}`)})
		default:
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	var out bytes.Buffer
	old := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = old })

	if code := cmdAgents([]string{"runs", "start", "fixer", "--prompt", "fix", "--variants", "codex, claude-code", "--test", "npm test", "--pick", "judge",
		"--judge-instructions", "small", "--fanout-budget", "2.50"}); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	f := got.Fanout
	if f == nil || !slices.Equal(f.Variants, []string{"codex", "claude-code"}) || f.Test != "npm test" || f.Pick != "judge" || f.Judge.Instructions != "small" || f.Judge.Preset != "codex" || len(f.Checks) != 1 || f.AIBudgetMillicents != 250_000 || *got.Prompt != "fix" {
		t.Fatalf("request %+v %+v", got, f)
	}
	for _, want := range []string{"* 2 claude-code c-2", "exited with code 1", "won by judge", `{"fixed":true}`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "\x1b[2J") {
		t.Error("a judge's text reached the terminal raw")
	}
	out.Reset()
	if code := cmdAgents([]string{"runs", "get", "run-1"}); code != 0 || !strings.Contains(out.String(), "Run run-1 of fixer v2: succeeded") || !strings.Contains(out.String(), "c-1") {
		t.Errorf("get: %d %s", code, out.String())
	}
}

// The flags change the agent's own fan-out; they do not drop the rest of it.
func TestFillAgentFanout(t *testing.T) {
	own := &api.AgentFanout{Count: 3, Variants: []string{"codex", "claude-code", "opencode"}, Checks: []api.AgentTestExpect{{Pointer: "/ok"}},
		Test: "npm test", Pick: "judge", AIBudgetMillicents: 7, Judge: &api.AgentFanoutJudge{Preset: "codex", Instructions: "strict"}}
	f := &api.AgentFanout{Count: 2}
	fillAgentFanout(f, own)
	if f.Count != 2 || !slices.Equal(f.Variants, []string{"codex", "claude-code"}) || len(f.Checks) != 1 || f.Test != "npm test" ||
		f.Pick != "judge" || f.AIBudgetMillicents != 7 || *f.Judge != *own.Judge {
		t.Errorf("filled %+v", f)
	}
	f = &api.AgentFanout{Variants: []string{"codex"}, Test: "make test", Pick: "first", AIBudgetMillicents: 9}
	fillAgentFanout(f, own)
	if f.Count != 0 || len(f.Variants) != 1 || f.Test != "make test" || f.Pick != "first" || f.AIBudgetMillicents != 9 || f.Judge != nil {
		t.Errorf("flags lost to the agent's own: %+v", f)
	}
	f = &api.AgentFanout{Count: 5}
	if fillAgentFanout(f, nil); f.Count != 5 || f.Test != "" {
		t.Errorf("no fan-out of its own: %+v", f)
	}
}

func TestAgentRunStartOptions(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "b"}, {"a", "--fanout", "-1"}} {
		if _, ok := parseAgentRunStart(args); ok {
			t.Errorf("%v was accepted", args)
		}
	}
	for _, args := range [][]string{{"a", "--test", "x"}, {"a", "--fanout", "2", "--fanout-budget", "0"}, {"a", "--checkout", "x"}, {"a", "--input", "[1]"}} {
		o, ok := parseAgentRunStart(args)
		if _, err := o.request(); !ok || err == nil {
			t.Errorf("%v: %v %v", args, ok, err)
		}
	}
	o, _ := parseAgentRunStart([]string{"a", "--fanout", "1"})
	if req, err := o.request(); err != nil || req.Fanout == nil || req.Fanout.Count != 1 {
		t.Errorf("--fanout 1: %+v %v", req.Fanout, err)
	}
	if req, err := (agentRunStartOptions{agent: "a"}).request(); err != nil || req.Fanout != nil {
		t.Errorf("no flag: %+v %v", req.Fanout, err)
	}
}
