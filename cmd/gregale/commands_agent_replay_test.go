// adr: 20261223120000
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

const savedCommit = "0123456789abcdef0123456789abcdef01234567"

// fakeReplayAPI has finished runs of the agent triage. The replay of run X is
// run re-X, in the state that ends says (succeeded by default).
type fakeReplayAPI struct {
	requests []api.CreateAgentDevRunRequest
	ends     map[string]string
	runs     map[string]api.AgentRun
	results  map[string]string
	inputs   api.AgentRunInputs
}

func (f *fakeReplayAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	id, sub, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1/agent-runs/"), "/")
	switch {
	case r.URL.Path == "/v1/agents/triage/dev-runs":
		var req api.CreateAgentDevRunRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.requests = append(f.requests, req)
		run := finishedRun("re-"+req.ReplayOf, agentRunSucceeded, 5)
		if state := f.ends[req.ReplayOf]; state != "" {
			run.State, run.Outcome = state, &api.AgentRunOutcome{Code: "exit_code"}
		}
		f.runs[run.ID] = run
		_ = json.NewEncoder(w).Encode(run)
	case r.URL.Path == "/v1/agent-runs" && r.URL.Query().Get("before") == "":
		_ = json.NewEncoder(w).Encode(api.AgentRunList{Items: f.list("queued", "stopped", "child", "a"), NextBefore: "a"})
	case r.URL.Path == "/v1/agent-runs":
		_ = json.NewEncoder(w).Encode(api.AgentRunList{Items: f.list("b", "c", "slow")})
	case sub == "inputs":
		_ = json.NewEncoder(w).Encode(f.inputs)
	case sub == "outputs":
		_ = json.NewEncoder(w).Encode(api.AgentRunOutputs{Result: json.RawMessage(f.results[id])})
	default:
		run, ok := f.runs[id]
		if !ok {
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(run)
	}
}

// list is a page of runs. Only slow and the runs of the fixture can be replayed.
func (f *fakeReplayAPI) list(ids ...string) []api.AgentRun {
	out := make([]api.AgentRun, 0, len(ids))
	for _, id := range ids {
		run, ok := f.runs[id]
		if !ok {
			run = finishedRun(id, map[string]string{"stopped": agentRunCancelled, "queued": "queued"}[id], 1)
			if id == "queued" {
				run.FinishedAt = nil
			}
			if id == "child" {
				run.State, run.ContinuedFrom = agentRunSucceeded, "a"
			}
		}
		out = append(out, run)
	}
	return out
}

func finishedRun(id, state string, seconds int) api.AgentRun {
	start := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Duration(seconds) * time.Second)
	return api.AgentRun{ID: id, Agent: "triage", AgentVersion: 3, State: state, StartedAt: &start, FinishedAt: &end, Usage: &api.AgentRunUsage{ModelSpendMillicents: 1000}}
}

func replayFixture(t *testing.T) (*fakeReplayAPI, *bytes.Buffer) {
	t.Helper()
	f := &fakeReplayAPI{ends: map[string]string{}, runs: map[string]api.AgentRun{"a": finishedRun("a", agentRunSucceeded, 10), "b": finishedRun("b", agentRunFailed, 10), "c": finishedRun("c", agentRunSucceeded, 10), "slow": finishedRun("slow", "timed_out", 10)},
		results: map[string]string{"a": `{"verdict":"ok"}`, "re-a": `{"verdict":"bad"}`, "b": `{}`, "re-b": `{}`, "c": `{}`, "re-c": `{}`}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_API", srv.URL)
	var out bytes.Buffer
	old := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = old })
	return f, &out
}

func replayedRuns(f *fakeReplayAPI) string {
	var ids []string
	for _, r := range f.requests {
		ids = append(ids, r.ReplayOf)
	}
	return strings.Join(ids, " ")
}

// adr: 20261223120000 §10 — the local version runs the latest finished runs
// again; a changed result is shown, and only a run that got worse fails.
func TestAgentReplay(t *testing.T) {
	f, out := replayFixture(t)
	dir := agentDevDir(t)
	if code := cmdAgents([]string{"replay", "triage", "--path", dir, "--last", "2", "--allow-tool", "gregale_browse"}); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if got := replayedRuns(f); got != "a b" {
		t.Fatalf("replayed %q", got)
	}
	if r := f.requests[0]; r.Prompt != "Triage it.\n" || r.SourceSHA256 != "" || r.Inputs != nil || r.Test == nil || len(r.Test.AllowTools) != 1 {
		t.Fatalf("request %+v", r)
	}
	for _, want := range []string{"/verdict: \"ok\" -> \"bad\"", "10s -> 5s", "1 of 2 results changed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	f.requests = nil
	if code := cmdAgents([]string{"replay", "triage", "--path", dir, "--last", "4"}); code != 0 || replayedRuns(f) != "a b c slow" {
		t.Fatalf("with a run that timed out: exit %d, replayed %q", code, replayedRuns(f))
	}
	f.requests, f.ends = nil, map[string]string{"b": agentRunFailed}
	if code := cmdAgents([]string{"replay", "triage", "--path", dir, "--run", "b"}); code != 0 || replayedRuns(f) != "b" {
		t.Fatalf("a run that failed before: exit %d, replayed %q", code, replayedRuns(f))
	}
	f.ends = map[string]string{"c": agentRunFailed}
	if code := cmdAgents([]string{"replay", "triage", "--path", dir, "--run", "c"}); code != 1 {
		t.Fatalf("a run that got worse: exit %d", code)
	}
	for _, args := range [][]string{{"--last", "0"}, {"--last", "21"}, {"--run", "missing"}} {
		f.requests = nil
		if code := cmdAgents(append([]string{"replay", "triage", "--path", dir}, args...)); code == 0 || len(f.requests) != 0 {
			t.Errorf("%v: exit %d, %d runs", args, code, len(f.requests))
		}
	}
}

// adr: 20261223120000 §10 — a past run becomes a case of the file, which
// keeps the rest of itself.
func TestAgentCapture(t *testing.T) {
	f, out := replayFixture(t)
	run := f.runs["a"]
	run.Checkout = &api.AgentCheckout{Repository: "acme/shop", Commit: savedCommit}
	run.GitHub = &api.AgentGitHubTarget{Repository: "Acme/shop", Number: 12}
	f.runs["a"], f.inputs = run, api.AgentRunInputs{Inputs: json.RawMessage(`{"pr":12345678901234567}`)}
	fakeGitHubIssue(t, http.StatusOK, `{"number":12,"pull_request":{"url":"x"}}`)
	dir := t.TempDir()
	writeFile(t, dir, "agents/triage.md", "Triage it.\n")
	writeFile(t, dir, "gregale.yaml", "# ours\nagents:\n  - name: triage # keep\n    harness: { preset: codex }\n    prompt: agents/triage.md\n")
	save := func(name string, more ...string) int {
		return cmdAgents(append([]string{"capture", "triage", "--path", dir, "--run", "a", "--case", name}, more...))
	}
	if code := save("one", "--expect", "/verdict=needs_work", "--expect", "/ok=false", "--expect", "/n=0", "--expect", `/s="7"`, "--expect", "/eq=a=b"); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if code := save("two", "--expect", "/ok=true"); code != 0 {
		t.Fatalf("a second case: exit %d", code)
	}
	body, err := os.ReadFile(filepath.Join(dir, "gregale.yaml"))
	if err != nil || !strings.Contains(string(body), "# ours") || !strings.Contains(string(body), "# keep") {
		t.Fatalf("%v\n%s", err, body)
	}
	m, err := gregalemanifest.ParseBytes(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := resolveLocalAgents(dir, m); err != nil {
		t.Fatal(err)
	}
	cases, err := m.Agents[0].AgentTests()
	if err != nil || len(cases) != 2 || string(cases[0].Inputs) != `{"pr":12345678901234567}` || cases[0].Checkout == nil || cases[0].Checkout.Commit != savedCommit || cases[0].PullRequest != 12 {
		t.Fatalf("cases %+v, %v", cases, err)
	}
	var equals []string
	for _, e := range cases[0].Expect {
		equals = append(equals, fmt.Sprintf("%s=%s", e.Pointer, e.Equals))
	}
	if got := strings.Join(equals, " "); got != `/verdict="needs_work" /ok=false /n=0 /s="7" /eq="a=b"` {
		t.Fatalf("checks %s", got)
	}
}

// fakeGitHubIssue answers what GitHub knows about a number.
func fakeGitHubIssue(t *testing.T, status int, body string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(strings.ToLower(r.URL.Path), "/repos/acme/shop/issues/") {
			t.Errorf("path %s", r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	old := githubAPIBase
	githubAPIBase = srv.URL
	t.Cleanup(func() { githubAPIBase = old })
	t.Setenv("GH_TOKEN", "mine")
}

// GitHub cannot always be asked; the case is saved, and says so.
func TestAgentCaptureUnknownPullRequest(t *testing.T) {
	fakeGitHubIssue(t, http.StatusNotFound, `{}`)
	warning, err := checkCapturedPullRequest(t.Context(), "acme/shop", 12)
	if err != nil || !strings.Contains(warning, "acme/shop#12") {
		t.Fatalf("%q %v", warning, err)
	}
}

// Nothing is written unless the whole case can be.
func TestAgentCaptureRefusals(t *testing.T) {
	fakeGitHubIssue(t, http.StatusOK, `{"number":3}`)
	const manifest = "agents:\n  - name: triage\n    harness: { preset: codex }\n    prompt: agents/triage.md\n"
	prompt := "its own"
	for name, tc := range map[string]struct {
		change func(*fakeReplayAPI, *api.AgentRun)
		args   []string
		file   bool // the inputs file exists
	}{
		"continued": {change: func(_ *fakeReplayAPI, r *api.AgentRun) { r.ContinuedFrom = "c" }},
		"context":   {change: func(_ *fakeReplayAPI, r *api.AgentRun) { r.Context = "docs" }},
		"issue": {change: func(_ *fakeReplayAPI, r *api.AgentRun) {
			r.GitHub = &api.AgentGitHubTarget{Repository: "acme/shop", Number: 3}
		}},
		"issue with a checkout": {change: func(_ *fakeReplayAPI, r *api.AgentRun) {
			r.GitHub = &api.AgentGitHubTarget{Repository: "acme/shop", Number: 3}
			r.Checkout = &api.AgentCheckout{Repository: "acme/shop", Commit: savedCommit}
		}},
		"other repository": {change: func(_ *fakeReplayAPI, r *api.AgentRun) {
			r.GitHub = &api.AgentGitHubTarget{Repository: "acme/shop", Number: 3}
			r.Checkout = &api.AgentCheckout{Repository: "acme/docs", Commit: savedCommit}
		}},
		"dev run":       {change: func(_ *fakeReplayAPI, r *api.AgentRun) { r.Trigger, r.Checkout = api.AgentRunTriggerDev, nil }},
		"other agent":   {change: func(_ *fakeReplayAPI, r *api.AgentRun) { r.Agent = "other" }},
		"own prompt":    {change: func(f *fakeReplayAPI, _ *api.AgentRun) { f.inputs.Prompt = &prompt }},
		"bad case name": {args: []string{"--case", "One"}},
		"no pointer":    {args: []string{"--expect", "verdict=x"}},
		"null":          {args: []string{"--expect", "/a=null"}},
		"file exists":   {file: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := replayFixture(t)
			f.inputs.Inputs = json.RawMessage(`{}`)
			if tc.change != nil {
				run := f.runs["a"]
				tc.change(f, &run)
				f.runs["a"] = run
			}
			dir := t.TempDir()
			writeFile(t, dir, "gregale.yaml", manifest)
			if tc.file {
				writeFile(t, dir, "agents/tests/triage-one.json", "mine")
			}
			args := append([]string{"capture", "triage", "--path", dir, "--run", "a", "--case", "one", "--expect", "/ok=true"}, tc.args...)
			if code := cmdAgents(args); code == 0 {
				t.Fatal("the case was saved")
			}
			if body, _ := os.ReadFile(filepath.Join(dir, "gregale.yaml")); string(body) != manifest {
				t.Errorf("gregale.yaml changed:\n%s", body)
			}
			kept, err := os.ReadFile(filepath.Join(dir, "agents", "tests", "triage-one.json"))
			if tc.file && string(kept) != "mine" || !tc.file && err == nil {
				t.Errorf("inputs file %q, %v", kept, err)
			}
		})
	}
}
