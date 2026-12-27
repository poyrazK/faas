package agents_test

// adr: 20261224211500 — a run goes back to a step of a finished one.

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestRewindRunRequests(t *testing.T) {
	const from = `{"continue_from":"` + runID + `","prompt":"go on"`
	post := func(store *fakeStore, workspaces, checkpoints bool, body string) (int, string, api.AgentRun) {
		t.Helper()
		h := newHandler(store)
		h.RunWorkspacesEnabled = func(state.Account) bool { return workspaces }
		h.RunCheckpointsEnabled = func(state.Account) bool { return checkpoints }
		rec := serve(h.CreateRun, api.PlanPro, http.MethodPost, "/v1/agents/triage/runs", body, map[string]string{"agent": "triage"})
		if rec.Code >= 400 {
			return rec.Code, problemCode(t, rec), api.AgentRun{}
		}
		var run api.AgentRun
		if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil {
			t.Fatal(err)
		}
		return rec.Code, "", run
	}
	rewound := &agentstore.Run{ID: "r2", State: agentstore.StateQueued, ContinuedFrom: runID, ContinuedFromStep: new(0)}
	for _, step := range []int{0, 5} {
		store := &fakeStore{run: rewound}
		body := from + `,"from_step":` + string(rune('0'+step)) + `}`
		code, _, run := post(store, true, true, body)
		if code != http.StatusAccepted || store.admission.ContinueFrom != runID || store.admission.FromStep == nil || *store.admission.FromStep != step {
			t.Fatalf("step %d: %d %+v", step, code, store.admission)
		}
		if run.ContinuedFromStep == nil || *run.ContinuedFromStep != 0 || run.ToolCallsAfterStep == nil || *run.ToolCallsAfterStep != 3 || store.countedAfter != runID+"/0" {
			t.Errorf("answered %+v, counted %q", run, store.countedAfter)
		}
	}
	// The run is admitted whether or not its predecessor's calls can be counted.
	if code, _, run := post(&fakeStore{run: rewound, countErr: errors.New("down")}, true, true, from+`,"from_step":1}`); code != http.StatusAccepted || run.ID != "r2" {
		t.Errorf("count failed: %d %+v", code, run)
	}
	for name, tc := range map[string]struct {
		workspaces, checkpoints bool
		want                    string
	}{
		"both off":        {false, false, api.CodeAgentRunWorkspacesUnavailable},
		"checkpoints off": {true, false, api.CodeAgentRunCheckpointsUnavailable},
	} {
		store := &fakeStore{}
		if code, problem, _ := post(store, tc.workspaces, tc.checkpoints, from+`,"from_step":1}`); code != http.StatusUnprocessableEntity || problem != tc.want || store.admission.Agent != "" {
			t.Errorf("%s: %d %s", name, code, problem)
		}
	}
	if code, _, _ := post(&fakeStore{}, true, false, from+`}`); code != http.StatusAccepted {
		t.Errorf("continuing from the end needs no checkpoints: %d", code)
	}
	for name, body := range map[string]string{
		"no continue_from": `{"prompt":"p","from_step":1}`,
		"negative":         from + `,"from_step":-1}`,
		"not a number":     from + `,"from_step":"last"}`,
	} {
		store := &fakeStore{}
		if code, _, _ := post(store, true, true, body); code != http.StatusBadRequest && code != http.StatusUnprocessableEntity || store.admission.Agent != "" {
			t.Errorf("%s: %d, admitted %+v", name, code, store.admission)
		}
	}
	if code, problem, _ := post(&fakeStore{err: agentstore.ErrCheckpointUnavailable}, true, true, from+`,"from_step":9}`); code != http.StatusConflict || problem != api.CodeAgentRunCheckpointUnavailable {
		t.Errorf("no such step: %d %s", code, problem)
	}
}

func TestVersionCheckpoints(t *testing.T) {
	const preset = `{"name":"t","harness":{"preset":"codex"},"prompt_template":"p"`
	for name, tc := range map[string]struct {
		body    string
		enabled bool
		ok      bool
	}{
		"asked":        {preset + `,"keep_workspace":true,"checkpoints":true}`, true, true},
		"not released": {preset + `,"keep_workspace":true,"checkpoints":true}`, false, false},
		"no workspace": {preset + `,"checkpoints":true}`, true, false},
		"own command":  {`{"name":"t","harness":{"preset":"codex","run":["sh"]},"prompt_template":"p","keep_workspace":true,"checkpoints":true}`, true, false},
	} {
		store := &fakeStore{}
		h := newHandler(store)
		h.RunWorkspacesEnabled = func(state.Account) bool { return true }
		h.RunCheckpointsEnabled = func(state.Account) bool { return tc.enabled }
		rec := serve(h.CreateAgent, api.PlanPro, http.MethodPost, "/v1/agents", tc.body, nil)
		var got api.Agent
		if (rec.Code == http.StatusCreated) != tc.ok || store.spec.Checkpoints != tc.ok {
			t.Errorf("%s: %d %s, stored %v", name, rec.Code, rec.Body, store.spec.Checkpoints)
		}
		if tc.ok && (json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Version == nil || !got.Version.Checkpoints) {
			t.Errorf("%s: answered %s", name, rec.Body)
		}
	}
}

func TestRunReportsItsSteps(t *testing.T) {
	expires := time.Now().Add(time.Hour)
	for name, tc := range map[string]struct {
		steps agentstore.RunSteps
		want  *api.AgentRunCheckpoints
	}{
		"none":        {},
		"steps":       {agentstore.RunSteps{Steps: []int{0, 1, 3}, ExpiresAt: expires, Stopped: "too_large"}, &api.AgentRunCheckpoints{Steps: []int{0, 1, 3}, Stopped: "too_large", ExpiresAt: &expires}},
		"only a stop": {agentstore.RunSteps{Stopped: "failed"}, &api.AgentRunCheckpoints{Steps: []int{}, Stopped: "failed"}},
	} {
		store := &fakeStore{run: &agentstore.Run{ID: runID, State: agentstore.StateSucceeded}, steps: tc.steps}
		rec := serve(newHandler(store).GetRun, api.PlanPro, http.MethodGet, "/v1/agent-runs/"+runID, "", map[string]string{"id": runID})
		var run api.AgentRun
		if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil {
			t.Fatal(err)
		}
		got := run.Checkpoints
		if (got == nil) != (tc.want == nil) || run.ToolCallsAfterStep != nil {
			t.Fatalf("%s: %s", name, rec.Body)
		}
		if got != nil && (got.Steps == nil || !slices.Equal(got.Steps, tc.want.Steps) || got.Stopped != tc.want.Stopped || (got.ExpiresAt == nil) != (tc.want.ExpiresAt == nil)) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
