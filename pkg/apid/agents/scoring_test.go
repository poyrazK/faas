package agents_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261222121500 amendment 8 — scoring needs its flag, a plan that grades,
// one of the version's own integrations, criteria and a budget.
func TestCreateAgentScoring(t *testing.T) {
	const criteria = `"criteria":[{"name":"accuracy","rubric":"Right?"}]`
	const ok = `{"model":"m","monthly_budget_millicents":500000,` + criteria + `}`
	for _, tc := range []struct {
		name, scoring, integrations string
		plan                        api.Plan
		on                          bool
		status                      int
		want                        string
	}{
		{"off", ok, "openai", api.PlanPro, false, 422, api.CodeAgentScoringUnavailable},
		{"on", ok, "openai", api.PlanPro, true, 201, ""},
		{"no integration", ok, "", api.PlanPro, true, 400, "needs a model integration"},
		{"unknown provider", strings.Replace(ok, `"model"`, `"provider":"x","model"`, 1), "openai", api.PlanPro, true, 400, "scoring.provider"},
		{"no budget", `{"model":"m",` + criteria + `}`, "openai", api.PlanPro, true, 400, "monthly budget"},
		{"no criteria", `{"model":"m","monthly_budget_millicents":1}`, "openai", api.PlanPro, true, 400, "1 to 5 criteria"},
		{"a name twice", `{"model":"m","monthly_budget_millicents":1,"criteria":[{"name":"a","rubric":"x"},{"name":"a","rubric":"y"}]}`, "openai", api.PlanPro, true, 400, "twice"},
		{"a bad name", `{"model":"m","monthly_budget_millicents":1,"criteria":[{"name":"A b","rubric":"x"}]}`, "openai", api.PlanPro, true, 400, "criteria[0].name"},
		{"sample", `{"model":"m","sample":101,"monthly_budget_millicents":1,` + criteria + `}`, "openai", api.PlanPro, true, 400, "percent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{}
			h := newHandler(store)
			h.ScoringEnabled = func(state.Account) bool { return tc.on }
			integrations := ""
			if tc.integrations != "" {
				integrations = `,"integrations":{"` + tc.integrations + `":"11111111-1111-4111-8111-111111111111"}`
			}
			body := `{"name":"t","harness":{"preset":"codex"},"prompt_template":"p","scoring":` + tc.scoring + integrations + `}`
			rec := serve(h.CreateAgent, tc.plan, http.MethodPost, "/v1/agents", body, nil)
			if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			if tc.status == 201 && (store.spec.Scoring == nil || store.spec.Scoring.Provider != "openai" || store.spec.Scoring.Sample != api.AgentScoringSampleDefault) {
				t.Fatalf("stored %+v", store.spec.Scoring)
			}
		})
	}
}

func TestResolveDeploymentScoring(t *testing.T) {
	const yaml = `agents:
  - name: triage
    harness: { preset: codex }
    prompt: agents/triage.md
    models: { openai: main }
    scoring:
      model: gpt-5-mini
      sample: 25
      monthly_budget_usd: "5.00"
      criteria: [{ name: accuracy, rubric: "Is the label right?" }]
    rollout: { share: 20, runs: 10, max_score_drop: 10 }
`
	store := &fakeStore{}
	h := newHandler(store)
	acct := state.Account{ID: "acct", Plan: api.PlanPro}
	_, prob := h.ResolveDeployment(context.Background(), acct, agentstore.DeployTarget{AppID: "app"}, manifestWithPrompt(t, yaml))
	if prob == nil || prob.Code != api.CodeAgentScoringUnavailable {
		t.Fatalf("switched off: %+v", prob)
	}
	h.ScoringEnabled = func(state.Account) bool { return true }
	if _, prob = h.ResolveDeployment(context.Background(), acct, agentstore.DeployTarget{AppID: "app"}, manifestWithPrompt(t, yaml)); prob != nil {
		t.Fatalf("%+v", prob)
	}
	spec := store.declared[0].Spec
	if s := spec.Scoring; s == nil || s.Provider != "openai" || s.Sample != 25 || s.MonthlyBudgetMillicents != 500_000 || s.Criteria[0].Name != "accuracy" {
		t.Fatalf("scoring %+v", s)
	}
	if spec.Rollout == nil || spec.Rollout.MaxScoreDrop != 10 {
		t.Fatalf("rollout %+v", spec.Rollout)
	}
}
