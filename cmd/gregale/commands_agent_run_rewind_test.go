package main_test

// adr: 20261224211500 — the CLI shows the steps of a run and what going back
// to one does not undo before it starts the new run.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// rewindAPI serves run-1, which called a tool after its steps 1 and 3, in
// timeline pages of two events.
type rewindAPI struct {
	dropped int64
	refuse  bool
	// lost: an attempt that took a step and called a tool came before.
	lost bool
	// overlap: step 3 began before the web_fetch ended, as with a subagent.
	overlap bool
	// untimed: step 2 does not say when it began.
	untimed bool
	// failed: the run failed after the web_fetch did, and its third model call
	// was refused.
	failed  bool
	created *api.CreateAgentRunRequest
}

func (f *rewindAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	at := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	events, third := []api.AgentRunEvent{}, `{"model":"m","step":3,"step_ms":1}`
	second := `{"model":"m","step":2,"step_ms":1}`
	if f.untimed {
		second = `{"model":"m","step":2}`
	}
	if f.overlap {
		third = `{"model":"m","step":3,"step_ms":150000}`
	}
	state, fetched, thirdKind := "succeeded", "ok", "model_call"
	if f.failed {
		state, fetched, thirdKind, third = "failed", "failed", "model_call_refused", `{"model":"m","step":3,"step_ms":1,"reason":"agent_run_budget"}`
	}
	for i, e := range [][2]string{{"state", `{"state":"running"}`}, {"model_call", `{"model":"m\u001b[2J","step":1,"step_ms":1}`}, {"tool_started", `{"tool":"web_fetch"}`},
		{"tool_finished", `{"tool":"web_fetch","status":"` + fetched + `"}`}, {"model_call", second}, {thirdKind, third},
		{"tool_finished", `{"tool":"github.merge","status":"ok"}`}} {
		events = append(events, api.AgentRunEvent{Seq: int64(i + 1), Type: e[0], At: at.Add(time.Duration(i) * time.Minute), Data: json.RawMessage(e[1])})
	}
	if f.lost {
		events = slices.Concat([]api.AgentRunEvent{{Type: "model_call", Data: json.RawMessage(`{"model":"m","step":1}`)},
			{Type: "tool_finished", Data: json.RawMessage(`{"tool":"web_search","status":"ok"}`)},
			{Type: "state", Data: json.RawMessage(`{"state":"queued","attempt":2,"reason":"transport_failed"}`)}}, events)
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/agent-runs/run-1":
		_ = json.NewEncoder(w).Encode(api.AgentRun{ID: "run-1", Agent: "coder", State: state, FinishedAt: &at,
			Checkpoints: &api.AgentRunCheckpoints{Steps: []int{0, 1, 3}, Stopped: "too_large", ExpiresAt: &at}})
	case "GET /v1/agent-runs/run-1/events":
		after, _ := strconv.Atoi(r.URL.Query().Get("after"))
		page := events[after:min(after+2, len(events))]
		_ = json.NewEncoder(w).Encode(api.AgentRunEventList{Items: page, NextAfter: int64(after + len(page)), Dropped: f.dropped, Finished: after+2 >= len(events)})
	case "POST /v1/agents/coder/runs":
		if f.refuse {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(api.Problem{Status: http.StatusConflict, Code: api.CodeAgentRunCheckpointUnavailable, Title: "Run cannot go back to that step"})
			return
		}
		f.created = &api.CreateAgentRunRequest{}
		_ = json.NewDecoder(r.Body).Decode(f.created)
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(api.AgentRun{ID: "run-2", Agent: "coder", State: "queued"})
	default:
		http.Error(w, fmt.Sprintf("unexpected %s %s", r.Method, r.URL), http.StatusNotFound)
	}
}

func (f *rewindAPI) run(t *testing.T, args ...string) (code int, out, errOut string) {
	t.Helper()
	srv := httptest.NewServer(f)
	defer srv.Close()
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	stderr, restoreErr := main.CaptureStderr(t)
	stdout, restoreOut := main.CaptureStdout(t)
	code = main.Run(append([]string{"agent", "run"}, args...))
	restoreOut()
	restoreErr()
	return code, stdout.String(), stderr.String()
}

func TestAgentRunSteps(t *testing.T) {
	code, out, errOut := (&rewindAPI{}).run(t, "steps", "run-1")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{"STEP", "(the run's start)", "2026-12-25T09:01:00Z", "web_fetch", "github.merge", "no further checkpoints: too_large", "agent run rewind run-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("stdout has an escape: %q", out)
	}
	code, out, _ = (&rewindAPI{}).run(t, "steps", "run-1", "--json")
	var report struct {
		Steps []struct {
			Step  int
			Tools []string
		}
	}
	if err := json.Unmarshal([]byte(out), &report); code != 0 || err != nil || len(report.Steps) != 3 || report.Steps[1].Tools[0] != "web_fetch" ||
		len(report.Steps[0].Tools) != 0 || report.Steps[2].Step != 3 {
		t.Fatalf("json %d %v: %s", code, err, out)
	}
}

// A run that went wrong says where, in the command to go back there.
func TestAgentRunStepsSuggestsOne(t *testing.T) {
	code, out, errOut := (&rewindAPI{failed: true}).run(t, "steps", "run-1")
	for _, want := range []string{"Suggested: step 1. web_fetch failed after this step", "rewind run-1 --step 1 --prompt", "m (refused: agent_run_budget)"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("exit %d %s: stdout lacks %q:\n%s", code, errOut, want, out)
		}
	}
	if _, out, _ = (&rewindAPI{}).run(t, "steps", "run-1"); strings.Contains(out, "Suggested") || !strings.Contains(out, "--step N") {
		t.Errorf("a run that succeeded has a suggestion:\n%s", out)
	}
}

func TestAgentRunRewind(t *testing.T) {
	for name, tc := range map[string]struct {
		args    []string
		api     rewindAPI
		started bool
		wantErr []string
		notErr  []string
	}{
		"confirmed": {args: []string{"--step", "1", "--yes"}, started: true, notErr: []string{"does not undo"}},
		// Nobody can answer in a test, so the command stops at the question.
		"asks": {args: []string{"--step", "1"}, wantErr: []string{"does not undo 2 tool calls", "web_fetch", "github.merge", "going back to a step"}},
		"asks about later calls only": {args: []string{"--step", "2"}, wantErr: []string{"does not undo 1 tool call made", "github.merge"},
			notErr: []string{"web_fetch"}},
		"asks about a subagent's calls": {args: []string{"--step", "3"}, api: rewindAPI{overlap: true}, wantErr: []string{"does not undo 2 tool calls", "web_fetch", "github.merge"}},
		"a step without its time":       {args: []string{"--step", "2"}, api: rewindAPI{untimed: true}, wantErr: []string{"does not undo 1 tool call", "timeline is incomplete"}},
		"a lost attempt's calls": {args: []string{"--step", "1"}, api: rewindAPI{lost: true}, wantErr: []string{"does not undo 2 tool calls"},
			notErr: []string{"web_search"}},
		"incomplete timeline": {args: []string{"--step", "1"}, api: rewindAPI{dropped: 4}, wantErr: []string{"timeline is incomplete"}},
		"no such step":        {args: []string{"--step", "2", "--yes"}, api: rewindAPI{refuse: true}, wantErr: []string{"agent run steps run-1"}},
		"no step":             {args: []string{"--yes"}, wantErr: []string{"usage: gregale agent run rewind"}},
	} {
		t.Run(name, func(t *testing.T) {
			code, out, errOut := tc.api.run(t, append([]string{"rewind", "run-1", "--prompt", "again"}, tc.args...)...)
			if (code == 0) != tc.started || (tc.api.created != nil) != tc.started {
				t.Fatalf("exit %d, created %+v\n%s\n%s", code, tc.api.created, out, errOut)
			}
			if c := tc.api.created; c != nil && (c.ContinueFrom != "run-1" || c.FromStep == nil || *c.FromStep != 1 || c.Prompt == nil || *c.Prompt != "again" || !strings.Contains(out, "run-2")) {
				t.Errorf("created %+v, printed %s", c, out)
			}
			for _, want := range tc.wantErr {
				if !strings.Contains(errOut, want) {
					t.Errorf("stderr lacks %q:\n%s", want, errOut)
				}
			}
			for _, not := range tc.notErr {
				if strings.Contains(errOut, not) {
					t.Errorf("stderr has %q:\n%s", not, errOut)
				}
			}
		})
	}
}
