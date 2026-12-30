package agents_test

// adr: 20261228090000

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

func TestToolRulePolicy(t *testing.T) {
	const refund = `"caller_tools":[{"name":"refund","description":"d"}],`
	for _, tc := range []struct {
		name, policy string
		off          bool
		want         string // empty: valid
	}{
		{name: "a rule", policy: refund + `"rules":[{"tool":"refund","when":[{"argument":"amount","op":"at_most","value":50}],"mode":"allow"}]`},
		{name: "a limit", policy: refund + `"limits":[{"tool":"refund","calls":3,"sum":{"argument":"amount","max":200},"over":"approve"}]`},
		{name: "switched off", off: true, policy: refund + `"limits":[{"tool":"refund","calls":3}]`, want: "not available yet"},
		{name: "a tool the policy lacks", policy: refund + `"rules":[{"tool":"other","when":[{"argument":"a","op":"present","value":true}],"mode":"deny"}]`, want: "must be a tool the policy allows or approves"},
		{name: "a denied tool", policy: `"tools":[{"name":"web_fetch","mode":"deny"}],"limits":[{"tool":"web_fetch","calls":1}]`, want: "must be a tool the policy allows or approves"},
		{name: "an unknown comparison", policy: refund + `"rules":[{"tool":"refund","when":[{"argument":"a","op":"matches","value":"x"}],"mode":"deny"}]`, want: "op must be one of"},
		{name: "a second limit", policy: refund + `"limits":[{"tool":"refund","calls":1},{"tool":"refund","calls":2}]`, want: "has a limit already"},
		{name: "code tools", policy: refund + `"code_tools":[{"name":"x"}]`, want: "comes from the agent's code"},
		{name: "unattended", policy: refund + `"unattended":true`, want: "set by Gregale"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{}
			h := newHandler(store)
			h.CallerToolsEnabled, h.ToolRulesEnabled = true, !tc.off
			w := serve(h.CreateAgent, api.PlanPro, http.MethodPost, "/v1/agents", createAgentBody(`,"capability_policy":{`+tc.policy+`}`), nil)
			if tc.want != "" {
				if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
					t.Fatalf("status %d: %s", w.Code, w.Body)
				}
				return
			}
			if p := store.spec.CapabilityPolicy; w.Code != http.StatusCreated || len(p.Rules)+len(p.Limits) != 1 {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
		})
	}
}

// apid applies the rules itself, so a caller holding a run's lease cannot
// skip what the gateway decides.
func TestRunCallChecksRules(t *testing.T) {
	policy := &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "gregale_browse", Mode: api.AgentCapabilityAllow}},
		Rules: []api.AgentToolRule{
			{Tool: "gregale_browse", Mode: api.AgentCapabilityDeny, Reason: "no admin pages",
				When: []api.AgentToolCondition{{Argument: "url", Op: api.AgentToolOpContains, Value: json.RawMessage(`"/admin"`)}}},
			{Tool: "gregale_browse", Mode: api.AgentCapabilityApprove,
				When: []api.AgentToolCondition{{Argument: "url", Op: api.AgentToolOpStartsWith, Value: json.RawMessage(`"https://pay."`)}}}}}
	for _, tc := range []struct{ name, url, want string }{
		{"no rule", "https://example.com/", ""},
		{"refused", "https://example.com/admin", "no admin pages"},
		{"not approved", "https://pay.example.com/", "needs the seller's approval"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunCallFixture()
			f.runs.policy = policy
			w := f.post(runCallBody(func(req *api.AgentRunToolCallRequest) { req.Arguments = json.RawMessage(`{"url":"` + tc.url + `"}`) }))
			if tc.want == "" {
				if len(f.admitted) != 1 {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				return
			}
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), tc.want) || len(f.admitted) != 0 {
				t.Fatalf("%d %s, admitted %d", w.Code, w.Body, len(f.admitted))
			}
		})
	}
}

// A deploy obeys the same switches as the API.
func TestResolveDeploymentMemoryAndRules(t *testing.T) {
	const yaml = `agents:
  - name: triage
    harness: { preset: codex }
    prompt: p.md
    models: { openai: main }
    record_content: true
    memory: { model: small-model }
    tools: { web_fetch: allow }
    tool_limits: [{ tool: web_fetch, calls: 2 }]
`
	acct := state.Account{ID: "acct", Plan: api.PlanPro}
	for _, tc := range []struct {
		name          string
		memory, rules bool
		want          string
	}{{"both on", true, true, ""}, {"memory off", false, true, "memory"}, {"rules off", true, false, "tool rules"}} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{}
			h := newHandler(store)
			h.ToolRulesEnabled = tc.rules
			h.MemoryEnabled = func(state.Account) bool { return tc.memory }
			_, prob := h.ResolveDeployment(context.Background(), acct, agentstore.DeployTarget{AppID: "app"}, manifestWithPrompt(t, yaml))
			if tc.want != "" {
				if prob == nil || !strings.Contains(prob.Title+prob.Detail, tc.want) {
					t.Fatalf("problem %+v", prob)
				}
				return
			}
			if prob != nil {
				t.Fatalf("problem %+v", prob)
			}
			spec := store.declared[0].Spec
			if spec.Memory == nil || spec.Memory.Model != "small-model" || spec.Memory.Provider != "openai" || len(spec.CapabilityPolicy.Limits) != 1 {
				t.Fatalf("spec %+v", spec)
			}
		})
	}
}
