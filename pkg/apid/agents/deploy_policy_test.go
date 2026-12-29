package agents_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const accessYAML = `agents:
  - name: triage
    harness: { preset: codex }
    prompt: agents/triage.md
    record_content: true
    keep_workspace: true
    loop_limit: 20
    rollout: { share: 20, runs: 10, max_spend_increase: 50 }
    taint_mode: deny
    tools: { web_search: allow }
    web_search:
      provider: tavily
      integration: search-tavily
      max_results: 4
      fallback: { provider: exa, integration: search-exa }
    connections:
      - name: tasks
        provider: linear
        tools: [{ name: save_issue }]
      - name: billing
        integration: billing-mcp
        path: /mcp
        tools: [{ name: lookup, read_only: true }]
`

// adr: 20261223120000 §1 — what an agent may reach is checked as the API
// does, and reaches the store with the names of the file.
func TestResolveDeploymentAccessSettings(t *testing.T) {
	store := &fakeStore{}
	h := newHandler(store)
	acct := state.Account{ID: "acct", Plan: api.PlanPro}
	resolve := func(yaml string) *api.Problem {
		_, prob := h.ResolveDeployment(context.Background(), acct, agentstore.DeployTarget{AppID: "app"}, manifestWithPrompt(t, yaml))
		return prob
	}
	if prob := resolve(accessYAML); prob == nil || !strings.Contains(prob.Detail, "not available yet") {
		t.Fatalf("switched off: %+v", prob)
	}
	h.WebSearchEnabled, h.ConnectionsEnabled = true, true
	if prob := resolve(accessYAML); prob == nil || prob.Code != api.CodeAgentRunWorkspacesUnavailable || !strings.Contains(prob.Detail, "agents.triage") || store.declared != nil {
		t.Fatalf("workspaces switched off: %+v", prob)
	}
	h.RunWorkspacesEnabled = func(state.Account) bool { return true }
	if prob := resolve(accessYAML); prob != nil {
		t.Fatalf("problem %+v", prob)
	}
	got := store.declared[0].Spec
	p := got.CapabilityPolicy
	if !got.RecordContent || !got.KeepWorkspace || got.LoopLimit != 20 || p.TaintMode != "deny" {
		t.Errorf("settings %+v, policy %+v", got, p)
	}
	if got.Rollout == nil || *got.Rollout != (api.AgentRolloutSettings{Share: 20, Runs: 10, MaxSpendIncrease: 50}) {
		t.Errorf("rollout %+v", got.Rollout)
	}
	type binding struct {
		Provider string `json:"provider"`
		ID       string `json:"integration_id"`
	}
	var web struct {
		Search struct {
			binding
			Max      int      `json:"max_results"`
			Fallback *binding `json:"fallback"`
		} `json:"search"`
	}
	if err := json.Unmarshal(p.Web, &web); err != nil || web.Search.binding != (binding{"tavily", "search-tavily"}) || web.Search.Max != 4 ||
		web.Search.Fallback == nil || *web.Search.Fallback != (binding{"exa", "search-exa"}) {
		t.Errorf("web %s, %v", p.Web, err)
	}
	c := p.Connections()
	if len(c) != 2 || c[0].Provider != "linear" || c[0].Integration != "" || c[1].Integration != "billing-mcp" || c[1].Path != "/mcp" ||
		p.Mode("tasks__save_issue") != "approve" || p.Mode("billing__lookup") != "allow" {
		t.Errorf("connections %+v", c)
	}
	// The API's own checks still apply to the file.
	if prob := resolve(strings.Replace(accessYAML, "path: /mcp", "path: /mcp?x=1", 1)); prob == nil || !strings.Contains(prob.Detail, ".path must be") {
		t.Errorf("a path with a query: %+v", prob)
	}
	store.err = &agentstore.ReferenceError{Agent: "triage", Kind: agentstore.ReferenceIntegration, Name: "billing-mcp"}
	if prob := resolve(accessYAML); prob == nil || prob.Status != http.StatusUnprocessableEntity || prob.Code != api.CodeAgentIntegrationInvalid || !strings.Contains(prob.Detail, "billing-mcp") {
		t.Errorf("an unknown integration: %+v", prob)
	}
}
