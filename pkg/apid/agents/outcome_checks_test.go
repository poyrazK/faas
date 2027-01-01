// adr: 20261225110748
package agents_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const outcomeYAML = `agents:
  - name: nightly
    harness: { preset: codex }
    prompt: p.md
    outcome_checks:
      - name: written
        sql: { database: main, query: "SELECT 1 FROM invoices WHERE run_id = $1", params: ["{{run.id}}"], expect: { rows: 1 } }
`

// Outcome checks reach a version once they are released to the account.
// Before that the key is unknown.
func TestResolveDeploymentTakesOutcomeChecks(t *testing.T) {
	store, acct := &fakeStore{}, state.Account{ID: "acct", Plan: api.PlanPro}
	h, m := newHandler(store), manifestWithPrompt(t, outcomeYAML)
	resolve := func() *api.Problem {
		_, prob := h.ResolveDeployment(t.Context(), acct, agentstore.DeployTarget{AppID: "app"}, m)
		return prob
	}
	for _, released := range []func(state.Account) bool{nil, func(state.Account) bool { return false }} {
		h.OutcomeChecksAllowed = released
		if prob := resolve(); prob == nil || !strings.Contains(prob.Detail, `agents.nightly: unknown key "outcome_checks"`) || store.declared != nil {
			t.Fatalf("before the release: %+v", prob)
		}
	}
	h.OutcomeChecksAllowed = func(a state.Account) bool { return a.ID == "acct" }
	if prob := resolve(); prob != nil {
		t.Fatalf("problem %+v", prob)
	}
	if got := store.declared[0].Spec.OutcomeChecks; len(got) != 1 || got[0].Name != "written" || got[0].WithinSec != 60 || got[0].SQL.Params[0] != "{{run.id}}" {
		t.Fatalf("checks %+v", got)
	}
}

func TestDevRunRefusesUnreleasedOutcomeChecks(t *testing.T) {
	f := &fakeDevStore{}
	w := postDevRun(t, f, "nightly", api.CreateAgentDevRunRequest{Manifest: outcomeYAML, Prompt: "Draft"})
	if w.Code < 400 || !strings.Contains(w.Body.String(), "outcome_checks") || f.admitted != 0 {
		t.Fatalf("status %d, admitted %d: %s", w.Code, f.admitted, w.Body)
	}
}

// An agent made through the API has no app whose data a check could read.
func TestAPIRefusesOutcomeChecks(t *testing.T) {
	const checks = `"outcome_checks":[{"name":"written","within_sec":60,"sql":{"database":"main","query":"SELECT 1","expect":{"rows":1}}}]`
	h := newHandler(&fakeStore{})
	h.OutcomeChecksAllowed = func(state.Account) bool { return true }
	created := serve(h.CreateAgent, api.PlanPro, http.MethodPost, "/v1/agents", `{"name":"a","harness":{"preset":"codex"},"prompt_template":"x",`+checks+`}`, nil)
	version := serve(h.CreateVersion, api.PlanPro, http.MethodPost, "/v1/agents/a/versions", `{"harness":{"preset":"codex"},"prompt_template":"x",`+checks+`}`, map[string]string{"agent": "a"})
	for name, rec := range map[string]string{"create": created.Body.String(), "version": version.Body.String()} {
		if !strings.Contains(rec, "gregale agent adopt") {
			t.Errorf("%s: %s", name, rec)
		}
	}
}

func TestGetRunShowsOutcomeChecks(t *testing.T) {
	store := &fakeStore{run: &agentstore.Run{ID: runID, State: agentstore.StateVerifying, CheckStatus: api.AgentOutcomeCheckPending},
		checks: []api.AgentRunOutcomeCheck{{Name: "written", State: api.AgentOutcomeCheckPending, Attempts: 2,
			Outcome: &api.AgentRunOutcome{Code: api.AgentOutcomeCodeNotMet, Message: "query returned 0 rows, expected 1"}}}}
	rec := serve(newHandler(store).GetRun, api.PlanPro, http.MethodGet, "/", "", map[string]string{"id": runID})
	var run api.AgentRun
	if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil || run.State != "verifying" || run.OutcomeCheckStatus != "pending" ||
		len(run.OutcomeChecks) != 1 || run.OutcomeChecks[0].Outcome.Code != "not_met" {
		t.Fatalf("run %s %v", rec.Body, err)
	}
}
