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
}
