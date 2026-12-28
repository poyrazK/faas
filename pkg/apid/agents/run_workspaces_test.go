package agents_test

// adr: 20261223080000

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestContinueRunRequests(t *testing.T) {
	path := map[string]string{"agent": "triage"}
	const from = `"continue_from":"` + runID + `"`
	post := func(store *fakeStore, on bool, body string) (int, string) {
		h := newHandler(store)
		h.RunWorkspacesEnabled = func(state.Account) bool { return on }
		rec := serve(h.CreateRun, api.PlanPro, http.MethodPost, "/v1/agents/triage/runs", body, path)
		if rec.Code < 400 {
			return rec.Code, ""
		}
		return rec.Code, problemCode(t, rec)
	}
	ok := `{` + from + `,"prompt":"go on","dedupe_key":"k"}`
	store := &fakeStore{}
	if code, _ := post(store, true, ok); code != http.StatusAccepted || store.admission.ContinueFrom != runID {
		t.Fatalf("continue: %d %+v", code, store.admission)
	}
	if code, problem := post(&fakeStore{}, false, ok); code != http.StatusUnprocessableEntity || problem != api.CodeAgentRunWorkspacesUnavailable {
		t.Errorf("flag off: %d %s", code, problem)
	}
	for name, body := range map[string]string{
		"no prompt":    `{` + from + `}`,
		"blank prompt": `{` + from + `,"prompt":" "}`,
		"not an ID":    `{"continue_from":"latest","prompt":"p"}`,
		"version":      `{` + from + `,"prompt":"p","version":2}`,
		"tenant":       `{` + from + `,"prompt":"p","tenant":"` + runID + `"}`,
		"checkout":     `{` + from + `,"prompt":"p","checkout":{"repository":"a/b","commit":"0123456789012345678901234567890123456789"}}`,
		"context":      `{` + from + `,"prompt":"p","context":"shop"}`,
		"github":       `{` + from + `,"prompt":"p","github":{"repository":"a/b","number":1}}`,
	} {
		store := &fakeStore{}
		if code, _ := post(store, true, body); code != http.StatusBadRequest && code != http.StatusUnprocessableEntity || store.admission.Agent != "" {
			t.Errorf("%s: %d, admitted %+v", name, code, store.admission)
		}
	}
	for err, want := range map[error]string{
		agentstore.ErrNotFinished:          api.CodeAgentRunNotFinished,
		agentstore.ErrWorkspaceUnavailable: api.CodeAgentRunWorkspaceUnavailable,
	} {
		if code, problem := post(&fakeStore{err: err}, true, ok); code != http.StatusConflict || problem != want {
			t.Errorf("%v: %d %s", err, code, problem)
		}
	}
}

func TestVersionKeepsWorkspacesOnlyOnceReleased(t *testing.T) {
	const body = `{"name":"t","harness":{"preset":"codex"},"prompt_template":"p","keep_workspace":true}`
	for _, on := range []bool{false, true} {
		store := &fakeStore{}
		h := newHandler(store)
		h.RunWorkspacesEnabled = func(state.Account) bool { return on }
		rec := serve(h.CreateAgent, api.PlanPro, http.MethodPost, "/v1/agents", body, nil)
		if (rec.Code == http.StatusCreated) != on || store.spec.KeepWorkspace != on {
			t.Errorf("enabled %v: %d, stored %v", on, rec.Code, store.spec.KeepWorkspace)
		}
	}
}

func TestRunReportsItsWorkspace(t *testing.T) {
	soon := time.Now().Add(time.Hour)
	for want, w := range map[string]*agentstore.Workspace{
		"":                           nil,
		api.AgentRunWorkspaceKept:    {Kept: true, Bytes: 7, Session: true, ExpiresAt: soon},
		api.AgentRunWorkspaceExpired: {Kept: true, Bytes: 7, ExpiresAt: time.Now().Add(-time.Hour)},
		api.AgentRunWorkspaceNotKept: {Reason: "too_large", ExpiresAt: soon},
	} {
		store := &fakeStore{run: &agentstore.Run{ID: runID, State: agentstore.StateSucceeded, ContinuedFrom: "earlier", Workspace: w}}
		rec := serve(newHandler(store).GetRun, api.PlanPro, http.MethodGet, "/v1/agent-runs/"+runID, "", map[string]string{"id": runID})
		var got api.AgentRun
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.ContinuedFrom != "earlier" {
			t.Fatalf("%s: %v %s", want, err, rec.Body)
		}
		switch {
		case want == "":
			if got.Workspace != nil {
				t.Errorf("unexpected workspace %+v", got.Workspace)
			}
		case got.Workspace == nil || got.Workspace.Status != want || got.Workspace.Reason != w.Reason ||
			(want == api.AgentRunWorkspaceKept) != (got.Workspace.ExpiresAt != nil && got.Workspace.Session):
			t.Errorf("%s: %+v", want, got.Workspace)
		}
	}
}
