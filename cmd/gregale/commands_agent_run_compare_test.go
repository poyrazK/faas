// adr: 20261224162000
package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

// compareServer has run-1 with two tries, of which the second won.
func compareServer(t *testing.T, chosen *api.ChooseAgentRunWinnerRequest) (stdout, stderr *bytes.Buffer) {
	t.Helper()
	start := time.Now()
	end := start.Add(90 * time.Second)
	run := api.AgentRun{ID: "run-1", Agent: "fixer", State: "succeeded", FinishedAt: &end, Fanout: &api.AgentRunFanout{Pick: "judge", WinnerRunID: "c-2", PickedBy: "judge",
		Reason: "smaller\x1b[2J", Candidates: []api.AgentRunFanoutCandidate{
			{RunID: "c-1", Preset: "codex", State: "succeeded", Verdict: "failed", Reason: "the test command exited with code 1", ModelSpendMillicents: 50_000, TestRunID: "t-1"},
			{RunID: "c-2", Preset: "claude-code", State: "succeeded", Verdict: "passed"}}}}
	member := func(id string) api.AgentRun {
		return api.AgentRun{ID: id, State: "succeeded", StartedAt: &start, FinishedAt: &end, Usage: &api.AgentRunUsage{ModelCalls: 7},
			FanoutMember: &api.AgentRunFanoutMember{RunID: "run-1", Role: "candidate"}}
	}
	replies := map[string]any{
		"GET /v1/agent-runs/run-1": run,
		"GET /v1/agent-runs/plain": api.AgentRun{ID: "plain", State: "succeeded", StartedAt: &start, FinishedAt: &end},
		"GET /v1/agent-runs/again": api.AgentRun{ID: "again", State: "succeeded", ContinuedFrom: "plain", ContinuedFromStep: new(int), StartedAt: &start, FinishedAt: &end,
			Usage: &api.AgentRunUsage{ModelSpendMillicents: 50_000, ModelCalls: 2, RefusedModelCalls: 3}},
		"GET /v1/agent-runs/plain/events":  api.AgentRunEventList{Finished: true},
		"GET /v1/agent-runs/plain/outputs": api.AgentRunOutputs{Result: json.RawMessage(`{"fixed":"\u001b[2Jno"}`), Files: []api.AgentOutputFile{{Name: "old.md"}, {Name: "same.md"}}},
		"GET /v1/agent-runs/again/outputs": api.AgentRunOutputs{Result: json.RawMessage(`{"fixed":"yes"}`), Files: []api.AgentOutputFile{{Name: "same.md"}}},
		"GET /v1/agent-runs/c-1":           member("c-1"),
		"GET /v1/agent-runs/c-2":           member("c-2"),
		"GET /v1/agent-runs/c-1/outputs":   api.AgentRunOutputs{Result: json.RawMessage(`{"fixed":"\u001b[2Jno"}`), Files: []api.AgentOutputFile{{Name: "report.md"}}},
		"GET /v1/agent-runs/c-2/outputs":   api.AgentRunOutputs{Files: []api.AgentOutputFile{{Name: api.AgentRepositoryChangesFile}}},
		"GET /v1/agent-runs/c-2/outputs/files/" + api.AgentRepositoryChangesFile: agentrunproto.RepositoryChanges{Files: []agentrunproto.RepositoryChange{
			{Path: "main.go", Content: []byte("x")}, {Path: "old.go", Deleted: true}}},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		key := r.Method + " " + r.URL.Path
		if key == "POST /v1/agent-runs/run-1/winner" {
			_ = json.NewDecoder(r.Body).Decode(chosen)
			_ = json.NewEncoder(w).Encode(run)
			return
		}
		reply, ok := replies[key]
		if !ok {
			http.Error(w, "unexpected "+key, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	stdout, stderr = &bytes.Buffer{}, &bytes.Buffer{}
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = stdout, stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })
	return stdout, stderr
}

func TestAgentRunCompare(t *testing.T) {
	out, errs := compareServer(t, nil)
	if code := cmdAgents([]string{"runs", "compare", "run-1"}); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	for _, want := range []string{"codex", "failed", "1m30s", "2*", "exited with code 1", "report.md", "main.go, old.go (deleted)", "picked by judge: smaller", "test run: t-1", "agent run choose run-1 TRY"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out.String(), "\x1b[2J") {
		t.Error("an agent's text reached the terminal raw")
	}
	if code := cmdAgents([]string{"runs", "compare", "plain"}); code == 0 || !strings.Contains(errs.String(), "nothing to compare") {
		t.Errorf("a single run: %d %s", code, errs)
	}
	if code := cmdAgents([]string{"runs", "compare", "c-1"}); code == 0 || !strings.Contains(errs.String(), "part of run run-1") {
		t.Errorf("a try: %d %s", code, errs)
	}
}

// adr: 20261224211500 — a run is compared with the one it went back in, or
// with any other by its ID.
func TestAgentRunComparePair(t *testing.T) {
	out, errs := compareServer(t, nil)
	for _, args := range [][]string{{"runs", "compare", "again"}, {"runs", "compare", "plain", "again"}} {
		out.Reset()
		if code := cmdAgents(args); code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, errs)
		}
		for _, want := range []string{"went back to step 0", "the first took 1m30s", "2 (+3 refused)", "/fixed", `"yes"`, "only in the first: old.md", "same: same.md", "was not deleted"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%v lacks %q:\n%s", args, want, out)
			}
		}
		if strings.Contains(out.String(), "\x1b[2J") {
			t.Error("an agent's text reached the terminal raw")
		}
	}
	if code := cmdAgents([]string{"runs", "compare", "a", "b", "c"}); code == 0 {
		t.Error("three runs were compared")
	}
}

func TestAgentRunChoose(t *testing.T) {
	var got api.ChooseAgentRunWinnerRequest
	out, errs := compareServer(t, &got)
	if code := cmdAgents([]string{"runs", "choose", "run-1", "1", "--deliver"}); code != 0 || got.RunID != "c-1" || !got.Deliver {
		t.Fatalf("exit %d, sent %+v: %s", code, got, errs)
	}
	if !strings.Contains(errs.String(), "did not pass") || !strings.Contains(out.String(), "agent run get c-1") {
		t.Errorf("choosing a try that failed said %s %s", out, errs)
	}
	got = api.ChooseAgentRunWinnerRequest{}
	if code := cmdAgents([]string{"runs", "choose", "run-1", "c-2"}); code != 0 || got.RunID != "c-2" || got.Deliver || !strings.Contains(out.String(), "Nothing was delivered") {
		t.Errorf("by run ID: exit %d, sent %+v: %s", code, got, out)
	}
	if code := cmdAgents([]string{"runs", "choose", "run-1", "3"}); code == 0 || !strings.Contains(errs.String(), "tries 1 to 2") {
		t.Errorf("an unknown try: %d %s", code, errs)
	}
}
