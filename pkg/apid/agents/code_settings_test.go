// adr: 20261226200000
package agents_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// everySettingYAML declares what sdk/node/test/fixtures/agent-definition.json
// says in code, apart from the agent's own tool and what names it.
const everySettingYAML = `agents:
  - name: support
    harness: { preset: codex }
    prompt: agents/support.md
    models: { openai: main }
    tools: { gregale_browse: allow, web_search: approve }
    sensitive: [gregale_browse]
    record_content: true
    loop_limit: 5
    pause_during_model_calls: false
    web_search: { provider: tavily, integration: search-tavily, max_results: 3, allow_domains: [example.com] }
    connections:
      - { name: billing, integration: billing-mcp, path: /mcp, trusted: true, tools: [{ name: lookup }, { name: save, read_only: true, mode: approve }] }
    caller_tools:
      - name: notify
        description: Tells the user.
        input_schema: { type: object, properties: { userName: { type: string } } }
        mode: allow
        timeout: 30s
    private:
      apps: [{ app: orders, read_only: true }]
      connectors: [{ connector: office, services: [orders-db], read_only: true }]
    tool_rules:
      - { tool: gregale_browse, when: [{ argument: url, op: in, value: ["https://a.example"] }], mode: deny }
    memory: { model: gpt-5-mini }
    scoring: { model: gpt-5-mini, sample: 20, monthly_budget_usd: "5.00", criteria: [{ name: helpful, rubric: It answers. }] }
    outcome_checks:
      - { name: paid, within: 90s, sql: { database: main, query: select 1, expect: { value: "1" } } }
      - { name: report, advisory: true, object: { bucket: reports, key: r.json, min_bytes: 1, any_age: true } }
      - { name: page, http: { path: /orders, expect: { status: 200, body_contains: [ok], headers: { X-Total: "1" }, json: { /orderId: 7 } } } }
    fanout: { count: 2, checks: [{ pointer: /reply, exists: true }], pick: escalate, retry: feedback, budget_usd: "1.00" }
`

func released(h *agents.Handler) {
	yes := func(state.Account) bool { return true }
	h.WebSearchEnabled, h.ConnectionsEnabled, h.CallerToolsEnabled, h.PrivateEnabled, h.ToolRulesEnabled = true, true, true, true, true
	h.MemoryEnabled, h.ScoringEnabled, h.OutcomeChecksAllowed, h.RunFanoutEnabled, h.RunWorkspacesEnabled = yes, yes, yes, yes, yes
}

func defineCode(t *testing.T, definition string, app state.App, setup func(*agents.Handler)) *fakeCodeStore {
	t.Helper()
	store := &fakeCodeStore{waiting: []agentstore.CodeVersion{{Agent: "support", Image: agentimage.Ref(codeDigest), Definition: definition,
		Code: agentstore.AgentCode{File: "agents/support.ts", AppID: "app"}}}}
	h := newHandler(&store.fakeStore)
	h.Store = store
	h.Account = func(context.Context, string) (state.Account, error) {
		return state.Account{ID: "acct", Plan: api.PlanPro}, nil
	}
	h.App = func(context.Context, string) (state.App, error) { return app, nil }
	setup(h)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // one pass
	h.RunCodeVersions(ctx)
	return store
}

// The SDK's tests compare the same file with what agentDefinition writes.
func TestEverySettingInCodeEqualsYAML(t *testing.T) {
	definition, err := os.ReadFile("../../../sdk/node/test/fixtures/agent-definition.json")
	if err != nil {
		t.Fatal(err)
	}
	yaml := &fakeStore{}
	h := newHandler(yaml)
	released(h)
	if _, prob := h.ResolveDeployment(context.Background(), state.Account{ID: "acct", Plan: api.PlanPro}, agentstore.DeployTarget{AppID: "app"},
		manifestWithPrompt(t, everySettingYAML)); prob != nil {
		t.Fatal(prob)
	}
	store := defineCode(t, string(definition), state.App{}, released)
	if len(store.defined) != 1 {
		t.Fatalf("refused %v", store.refused)
	}
	got, want := store.defined[0].Spec, yaml.declared[0].Spec
	policy := *got.CapabilityPolicy
	if len(policy.CodeTools) != 1 || len(policy.Rules) != 2 || policy.Rules[0].Tool != "refund" || len(policy.Limits) != 1 || policy.Limits[0].Sum.Max != "200.5" {
		t.Fatalf("the agent's own tool: %+v", policy)
	}
	policy.CodeTools, policy.Rules, policy.Limits = nil, policy.Rules[1:], nil
	got.CapabilityPolicy, got.Harness, got.PromptTemplate = &policy, want.Harness, want.PromptTemplate
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Fatalf("in code %s\nin yaml %s", a, b)
	}
}

// A setting that is not released, or that the app cannot have, refuses the
// version with a reason.
func TestCodeSettingsRefused(t *testing.T) {
	const model = `{"version":1,"model":{"provider":"openai","model":"m"},"record_content":true,"agent_tools":[{"name":"notify","description":"d"}]`
	sql := `,"outcome_checks":[{"name":"paid","sql":{"database":"main","query":"select 1","expect":{"rows":1}}}]}`
	if store := defineCode(t, model+`,"memory":{"model":"m"}}`, state.App{}, released); len(store.defined) != 1 || store.defined[0].Spec.Memory.Provider != "openai" {
		t.Fatalf("memory with the only integration: refused %v", store.refused)
	}
	for name, tc := range map[string]struct {
		more, want string
		app        state.App
		setup      func(*agents.Handler)
	}{
		"fanout":         {more: `,"fanout":{"count":2}}`, want: "cannot fan out", setup: func(h *agents.Handler) { h.RunFanoutEnabled = nil }},
		"memory":         {more: `,"memory":{"model":"m"}}`, want: "memory", setup: func(h *agents.Handler) { h.MemoryEnabled = nil }},
		"scoring":        {more: `,"scoring":{"model":"m","monthly_budget_usd":"1","criteria":[{"name":"a","rubric":"b"}]}}`, want: "scoring", setup: func(h *agents.Handler) { h.ScoringEnabled = nil }},
		"outcome checks": {more: sql, want: "outcome_checks", setup: func(h *agents.Handler) { h.OutcomeChecksAllowed = nil }},
		"no process":     {more: sql, want: "without a process", app: state.App{Type: state.AppTypeAgents}},
		"rule":           {more: `,"tool_rules":[{"tool":"other","when":[{"argument":"a","op":"equals","value":1}],"mode":"deny"}]}`, want: "other must be a tool"},
		"same name":      {more: `,"caller_tools":[{"name":"notify","description":"d"}]}`, want: "notify is also a tool"},
		"judge":          {more: `,"fanout":{"count":2,"pick":"judge"}}`, want: "judge needs an agent with harness.preset"},
	} {
		t.Run(name, func(t *testing.T) {
			store := defineCode(t, model+tc.more, tc.app, func(h *agents.Handler) {
				released(h)
				if tc.setup != nil {
					tc.setup(h)
				}
			})
			if len(store.refused) != 1 || !strings.Contains(store.refused[0], tc.want) {
				t.Fatalf("refused %v, want %q", store.refused, tc.want)
			}
		})
	}
}
