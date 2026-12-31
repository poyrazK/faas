package agents_test

// adr: 20261224162000

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentfanout"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestFanoutRunRequests(t *testing.T) {
	post := func(plan api.Plan, on bool, body string) (*fakeStore, int, string) {
		store := &fakeStore{latest: agentstore.VersionSpec{Harness: agentstore.Harness{Preset: "codex"}, Integrations: map[string]string{"openai": "i-1"}}}
		h := newHandler(store)
		h.RunFanoutEnabled = func(state.Account) bool { return on }
		h.RunWorkspacesEnabled = func(state.Account) bool { return true }
		rec := serve(h.CreateRun, plan, http.MethodPost, "/v1/agents/triage/runs", body, map[string]string{"agent": "triage"})
		if rec.Code < 400 {
			return store, rec.Code, ""
		}
		return store, rec.Code, problemCode(t, rec) + " " + rec.Body.String()
	}
	store, code, problem := post(api.PlanPro, true, `{"fanout":{"count":3,"test":"npm test"}}`)
	if f := store.admission.Fanout; code != http.StatusAccepted || f == nil || f.Count != 3 || f.Test != "npm test" {
		t.Fatalf("%d %s %+v", code, problem, f)
	}
	if store, code, _ := post(api.PlanFree, false, `{"fanout":{"count":1}}`); code != http.StatusAccepted || store.admission.Fanout == nil {
		t.Errorf("one run is not a fan-out: %d", code)
	}
	for name, tc := range map[string]struct {
		plan api.Plan
		on   bool
		body string
		want string
	}{
		"flag off":           {api.PlanPro, false, `{"fanout":{"count":2}}`, api.CodeAgentRunFanoutUnavailable},
		"with continue_from": {api.PlanPro, true, `{"continue_from":"` + runID + `","prompt":"p","fanout":{"count":2}}`, "omit fanout"},
		"flag off, extended": {api.PlanPro, false, `{"fanout":{"extend":true}}`, api.CodeAgentRunFanoutUnavailable},
	} {
		store, code, problem := post(tc.plan, tc.on, tc.body)
		if code < 400 || store.admission.Agent != "" || !strings.Contains(problem, tc.want) {
			t.Errorf("%s: %d %s", name, code, problem)
		}
	}
}

// The admission checks the fan-out against the version it runs.
func TestRefusedFanoutsAreExplained(t *testing.T) {
	for want, err := range map[string]error{
		"AgentFanoutRunsMax": &agentfanout.LimitError{Max: 3, Observed: 4},
		"no such model":      errors.New("no such model"),
	} {
		h := newHandler(&fakeStore{err: &agentstore.FanoutError{Err: err}})
		h.RunFanoutEnabled = func(state.Account) bool { return true }
		rec := serve(h.CreateRun, api.PlanPro, http.MethodPost, "/v1/agents/triage/runs", `{"fanout":{"count":4}}`, map[string]string{"agent": "triage"})
		if rec.Code < 400 || rec.Code >= 500 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%v: %d %s", err, rec.Code, rec.Body)
		}
	}
}

func TestVersionFanout(t *testing.T) {
	const body = `{"name":"t","harness":{"preset":"codex"},"prompt_template":"p","integrations":{"openai":"11111111-1111-1111-1111-111111111111","anthropic":"22222222-2222-2222-2222-222222222222"},"fanout":{"variants":["codex","claude-code"]}}`
	for _, on := range []bool{false, true} {
		store := &fakeStore{}
		h := newHandler(store)
		h.RunFanoutEnabled = func(state.Account) bool { return on }
		rec := serve(h.CreateAgent, api.PlanPro, http.MethodPost, "/v1/agents", body, nil)
		if (rec.Code == http.StatusCreated) != on || (store.spec.Fanout != nil) != on {
			t.Errorf("enabled %v: %d %s", on, rec.Code, rec.Body)
		}
	}
}

func TestRunReportsItsFanout(t *testing.T) {
	run := agentstore.Run{ID: runID, State: agentstore.StateSucceeded, Fanout: &agentstore.Fanout{Spec: api.AgentFanout{Count: 2, Pick: "judge"},
		WinnerRunID: "b", PickedBy: "judge", Reason: "smaller", Members: []agentstore.FanoutMember{
			{RunID: "a", Role: "candidate", Ordinal: 1, State: "failed", Verdict: "failed"},
			{RunID: "b", Role: "candidate", Ordinal: 2, State: "succeeded", Verdict: "passed", SpentMillicents: 7},
			{RunID: "t", Role: "test", Ordinal: 2}, {RunID: "j", Role: "judge"}}}}
	rec := serve(newHandler(&fakeStore{run: &run}).GetRun, api.PlanPro, http.MethodGet, "/v1/agent-runs/"+runID, "", map[string]string{"id": runID})
	var got api.AgentRun
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Fanout == nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if f := got.Fanout; f.JudgeRunID != "j" || f.WinnerRunID != "b" || len(f.Candidates) != 2 || f.Candidates[1].TestRunID != "t" ||
		f.Candidates[0].TestRunID != "" || f.Candidates[1].ModelSpendMillicents != 7 {
		t.Fatalf("fan-out %+v", f)
	}
}

func TestChooseWinner(t *testing.T) {
	path := map[string]string{"id": runID}
	store := &fakeStore{}
	rec := serve(newHandler(store).ChooseWinner, api.PlanPro, http.MethodPost, "/", `{"run_id":"b","deliver":true}`, path)
	if rec.Code != http.StatusOK || store.chosen != runID+" b true" || len(store.audits) != 1 || store.audits[0] != "agent_run.winner_chosen" {
		t.Errorf("%d %s chose %q, audits %v", rec.Code, rec.Body, store.chosen, store.audits)
	}
	if rec := serve(newHandler(&fakeStore{}).ChooseWinner, api.PlanPro, http.MethodPost, "/", `{}`, path); rec.Code != http.StatusBadRequest {
		t.Errorf("without a candidate: %d", rec.Code)
	}
	for err, want := range map[error]string{
		agentstore.ErrNotFanout:    api.CodeAgentRunNotFanout,
		agentstore.ErrFanoutOpen:   api.CodeAgentRunNotFinished,
		agentstore.ErrNotCandidate: api.CodeAgentRunCandidateInvalid,
		agentstore.ErrNoDeliveries: api.CodeAgentRunNoDeliveries,
		agentstore.ErrDelivering:   api.CodeAgentRunDelivering,
		agentstore.ErrNotFound:     "not_found",
	} {
		store := &fakeStore{err: err}
		rec := serve(newHandler(store).ChooseWinner, api.PlanPro, http.MethodPost, "/", `{"run_id":"b"}`, path)
		if rec.Code < 400 || rec.Code >= 500 || !strings.Contains(rec.Body.String(), want) || len(store.audits) != 0 {
			t.Errorf("%v: %d %s", err, rec.Code, rec.Body)
		}
		// What can clear is not stored for its Idempotency-Key.
		if waits := errors.Is(err, agentstore.ErrFanoutOpen) || errors.Is(err, agentstore.ErrDelivering); waits != (rec.Header().Get("Retry-After") != "") {
			t.Errorf("%v: Retry-After %q", err, rec.Header().Get("Retry-After"))
		}
	}
}

func TestRunReportsAChosenWinner(t *testing.T) {
	run := agentstore.Run{ID: runID, State: agentstore.StateSucceeded, Fanout: &agentstore.Fanout{WinnerRunID: "b", ChosenRunID: "a", PickedBy: "judge", Reason: "smaller"}}
	rec := serve(newHandler(&fakeStore{run: &run}).GetRun, api.PlanPro, http.MethodGet, "/", "", map[string]string{"id": runID})
	var got api.AgentRun
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Fanout == nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if f := got.Fanout; f.WinnerRunID != "a" || f.AutomaticWinnerRunID != "b" || f.PickedBy != api.AgentFanoutPickedPerson || f.Reason != "" {
		t.Errorf("fan-out %+v", f)
	}
}
