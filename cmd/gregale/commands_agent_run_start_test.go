// adr: 20261224162000
package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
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
	if f == nil || !f.Extend || !slices.Equal(f.Variants, []string{"codex", "claude-code"}) || f.Test != "npm test" || f.Pick != "judge" || f.Judge.Instructions != "small" || f.AIBudgetMillicents != 250_000 || *got.Prompt != "fix" {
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
	if code := cmdAgents([]string{"runs", "get", "run-1"}); code != 0 || !strings.Contains(out.String(), "fixer version 2") || !strings.Contains(out.String(), "c-1") {
		t.Errorf("get: %d %s", code, out.String())
	}
}

func TestAgentRunStartOptions(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "b"}, {"a", "--fanout", "-1"}} {
		if _, ok := parseAgentRunStart(args); ok {
			t.Errorf("%v was accepted", args)
		}
	}
	for _, args := range [][]string{{"a", "--test", "x"}, {"a", "--retry", "fresh"}, {"a", "--fanout", "2", "--fanout-budget", "0"}, {"a", "--checkout", "x"}, {"a", "--input", "[1]"}} {
		o, ok := parseAgentRunStart(args)
		if _, err := o.request(); !ok || err == nil {
			t.Errorf("%v: %v %v", args, ok, err)
		}
	}
	retry, _ := parseAgentRunStart([]string{"a", "--fanout", "2", "--pick", "escalate", "--retry", "fresh"})
	if req, err := retry.request(); err != nil || !reflect.DeepEqual(req.Fanout, &api.AgentFanout{Extend: true, Count: 2, Pick: "escalate", Retry: "fresh"}) {
		t.Errorf("--retry fresh: %+v %v", req.Fanout, err)
	}
	o, _ := parseAgentRunStart([]string{"a", "--fanout", "1"})
	if req, err := o.request(); err != nil || req.Fanout == nil || !reflect.DeepEqual(*req.Fanout, api.AgentFanout{Count: 1}) {
		t.Errorf("--fanout 1: %+v %v", req.Fanout, err)
	}
	if req, err := (agentRunStartOptions{agent: "a"}).request(); err != nil || req.Fanout != nil {
		t.Errorf("no flag: %+v %v", req.Fanout, err)
	}
}
