// adr: 20261223120000
package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentRollout(t *testing.T) {
	r := api.AgentRollout{Agent: "triage", State: api.AgentRolloutRunning, Settings: api.AgentRolloutSettings{Share: 20, Runs: 10, MaxSpendIncrease: 50},
		Old: api.AgentRolloutSide{Version: 1, Finished: 50, Failed: 2, ModelSpendMillicents: 5_000_000}, New: api.AgentRolloutSide{Version: 2, Finished: 3}}
	var actions []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/v1/agents/triage/rollout" {
			http.Error(w, "unexpected "+req.URL.Path, http.StatusNotFound)
			return
		}
		out := r
		if req.Method == http.MethodPost {
			var body api.AgentRolloutRequest
			_ = json.NewDecoder(req.Body).Decode(&body)
			actions = append(actions, body.Action)
			out.State, out.Reason = map[string]string{"promote": "completed", "rollback": "reverted"}[body.Action], api.AgentRolloutReasonPerson
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_API", srv.URL)
	var out bytes.Buffer
	old := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = old })
	for action, want := range map[string]string{"get": "takes 20% of runs until 10 have finished", "promote": "Version 2 of triage takes all runs", "rollback": "went back to version 1 from version 2: a person"} {
		out.Reset()
		if code := cmdAgents([]string{"rollout", action, "triage"}); code != 0 || !strings.Contains(out.String(), want) || !strings.Contains(out.String(), "1.00") {
			t.Errorf("%s: exit %d:\n%s", action, code, out.String())
		}
	}
	if len(actions) != 2 {
		t.Fatalf("actions %v", actions)
	}
	for _, args := range [][]string{{}, {"pause", "triage"}, {"get"}} {
		if code := cmdAgents(append([]string{"rollout"}, args...)); code == 0 {
			t.Errorf("%v was accepted", args)
		}
	}
	r.State, r.Reason = api.AgentRolloutReverted, api.AgentRolloutReasonSpend
	if got := agentRolloutSummary(r); !strings.Contains(got, "over 50% more") {
		t.Errorf("summary %q", got)
	}
	r.Reason = api.AgentRolloutReasonScore
	r.Old.Scores, r.New.Scores = []api.AgentRolloutScore{{Name: "accuracy", Runs: 9, Average: 0.8}}, []api.AgentRolloutScore{{Name: "accuracy", Runs: 5, Average: 0.6}}
	out.Reset()
	printAgentRollout(r)
	if got := out.String(); !strings.Contains(got, "scored lower on accuracy (average 0.60, was 0.80)") || !strings.Contains(got, "GRADED RUNS") {
		t.Errorf("scores:\n%s", got)
	}
}

func TestAgentScoring(t *testing.T) {
	status := api.AgentScoringStatus{Agent: "triage", Version: 3, SpentMillicents: 123_000, GradedToday: 7, DailyLimit: 500,
		Settings:        &api.AgentScoring{Model: "gpt-5-mini", Sample: 10, MonthlyBudgetMillicents: 500_000, Criteria: []api.AgentScoringCriterion{{Name: "accuracy"}, {Name: "tone"}}},
		Runs:            []api.AgentGradingCount{{State: "done", Runs: 40}, {State: "skipped", Reason: api.AgentGradingDailyLimit, Runs: 2}},
		AgentGradeCheck: api.AgentGradeCheck{Unchecked: []string{"run-2"}, Agreement: []api.AgentGradeAgreement{{Name: "tone", Runs: 5, Near: 4, Furthest: []api.AgentGradePair{{ID: "run-1", Model: 1, People: 0.25}}}}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/v1/agents/triage/scoring" {
			http.Error(w, "unexpected "+req.URL.Path, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(status)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_API", srv.URL)
	var out bytes.Buffer
	old := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = old })
	run := func() string {
		out.Reset()
		if code := cmdAgents([]string{"scoring", "get", "triage"}); code != 0 {
			t.Fatalf("exit %d", code)
		}
		return out.String()
	}
	got := run()
	for _, want := range []string{"gpt-5-mini grades 10% of the succeeded runs of triage on accuracy, tone", "1.23 of", "7 of 500", "skipped: daily limit", "run-1 (model 1.00, people 0.25)", "gregale agent score set run-2"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing from\n%s", want, got)
		}
	}
	status.Settings, status.Runs = nil, nil
	if got := run(); !strings.Contains(got, "has no scoring") {
		t.Errorf("without scoring:\n%s", got)
	}
	for _, args := range [][]string{{}, {"set", "triage"}, {"get"}} {
		if code := cmdAgents(append([]string{"scoring"}, args...)); code == 0 {
			t.Errorf("%v was accepted", args)
		}
	}
}
