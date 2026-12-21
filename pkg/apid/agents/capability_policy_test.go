package agents_test

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
)

// adr: 20261027090016 amendment 1 — a version's capability policy names only
// tools the gateway has, in allow or deny mode, with a tool-call budget
// within the plan; fields whose rollout step has not shipped are refused, so
// no seller believes a rule is enforced that is not.
func TestCreateAgentCapabilityPolicy(t *testing.T) {
	const base = `{"name":"t","harness":{"preset":"codex"},"prompt_template":"p","capability_policy":`
	for _, tc := range []struct {
		name, plan, policy string
		status             int
		code               string
		want               *api.AgentCapabilityPolicy
	}{
		{"allow web_fetch", "pro", `{"tools":[{"name":"web_fetch","mode":"allow"}]}`, http.StatusCreated, "",
			&api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "web_fetch", Mode: "allow"}}}},
		{"budget", "pro", `{"tools":[{"name":"web_fetch","mode":"allow"}],"budgets":{"tool_calls":200}}`, http.StatusCreated, "",
			&api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "web_fetch", Mode: "allow"}},
				Budgets: &api.AgentCapabilityBudgets{ToolCalls: 200}}},
		{"empty is dropped", "pro", `{}`, http.StatusCreated, "", nil},
		{"deny only", "pro", `{"tools":[{"name":"web_fetch","mode":"deny"}]}`, http.StatusCreated, "",
			&api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "web_fetch", Mode: "deny"}}}},
		{"allow gregale_browse", "pro", `{"tools":[{"name":"gregale_browse","mode":"allow"}]}`, http.StatusCreated, "",
			&api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "gregale_browse", Mode: "allow"}}}},
		{"approve gregale_sandbox", "pro", `{"tools":[{"name":"gregale_sandbox","mode":"approve"},{"name":"gregale_browser","mode":"allow"}]}`, http.StatusCreated, "",
			&api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "gregale_sandbox", Mode: "approve"}, {Name: "gregale_browser", Mode: "allow"}}}},
		{"unknown tool", "pro", `{"tools":[{"name":"web_fetches","mode":"allow"}]}`, http.StatusBadRequest, api.CodeValidation, nil},
		{"named twice", "pro", `{"tools":[{"name":"web_fetch","mode":"allow"},{"name":"web_fetch","mode":"deny"}]}`, http.StatusBadRequest, api.CodeValidation, nil},
		{"approve", "pro", `{"tools":[{"name":"web_fetch","mode":"approve"}]}`, http.StatusCreated, "",
			&api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "web_fetch", Mode: "approve"}}}},
		{"bad mode", "pro", `{"tools":[{"name":"web_fetch","mode":"maybe"}]}`, http.StatusBadRequest, api.CodeValidation, nil},
		{"negative budget", "pro", `{"budgets":{"tool_calls":-1}}`, http.StatusBadRequest, api.CodeValidation, nil},
		{"budget over plan", "hobby", `{"budgets":{"tool_calls":1001}}`, http.StatusForbidden, api.CodeAgentLimit, nil},
		{"taint not yet", "pro", `{"taint_mode":"deny"}`, http.StatusBadRequest, api.CodeValidation, nil},
		{"sensitive not yet", "pro", `{"sensitive":["web_fetch"]}`, http.StatusBadRequest, api.CodeValidation, nil},
		{"web not yet", "pro", `{"web":{"tier":1}}`, http.StatusBadRequest, api.CodeValidation, nil},
		{"data not yet", "pro", `{"data":{}}`, http.StatusBadRequest, api.CodeValidation, nil},
		{"unknown field", "pro", `{"tools":[],"memory":true}`, http.StatusBadRequest, api.CodeValidation, nil},
	} {
		store := &fakeStore{}
		rec := serve(newHandler(store).CreateAgent, api.Plan(tc.plan), http.MethodPost, "/v1/agents", base+tc.policy+`}`, nil)
		if rec.Code != tc.status {
			t.Errorf("%s: status %d, want %d: %s", tc.name, rec.Code, tc.status, rec.Body)
			continue
		}
		if tc.code != "" && problemCode(t, rec) != tc.code {
			t.Errorf("%s: code %s, want %s", tc.name, problemCode(t, rec), tc.code)
		}
		if tc.status == http.StatusCreated && !reflect.DeepEqual(store.spec.CapabilityPolicy, tc.want) {
			t.Errorf("%s: stored policy %+v, want %+v", tc.name, store.spec.CapabilityPolicy, tc.want)
		}
	}
}

// adr: 20261027090016 amendment 4 rollout step 7 — a preset version created
// without a capability policy stores the presets' reviewed default; an image
// version, and a version created with an empty policy, reach only models.
func TestCreateAgentPresetDefaultPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       *api.AgentCapabilityPolicy
	}{
		{"preset without policy", `{"name":"t","harness":{"preset":"claude-code"},"prompt_template":"p"}`, agents.PresetDefaultPolicy()},
		{"preset with empty policy", `{"name":"t","harness":{"preset":"codex"},"prompt_template":"p","capability_policy":{}}`, nil},
		{"image without policy", `{"name":"t","harness":{"image":"ghcr.io/acme/agent:1","run":["agent"]},"prompt_template":"p"}`, nil},
	} {
		store := &fakeStore{}
		rec := serve(newHandler(store).CreateAgent, api.Plan("pro"), http.MethodPost, "/v1/agents", tc.body, nil)
		if rec.Code != http.StatusCreated {
			t.Errorf("%s: status %d: %s", tc.name, rec.Code, rec.Body)
			continue
		}
		if !reflect.DeepEqual(store.spec.CapabilityPolicy, tc.want) {
			t.Errorf("%s: stored policy %+v, want %+v", tc.name, store.spec.CapabilityPolicy, tc.want)
		}
	}
}

// adr: 20261027090016 §3 — the presets' default is read-only web: every
// tool it allows is web_fetch or a call-class catalog tool that is not
// sensitive, and it sets no budget below the plan's.
func TestPresetDefaultPolicyIsReadOnlyWeb(t *testing.T) {
	p := agents.PresetDefaultPolicy()
	if p.Budgets != nil || len(p.Sensitive) > 0 || p.TaintMode != "" || len(p.Web) > 0 || len(p.Data) > 0 || len(p.Tools) == 0 {
		t.Fatalf("PresetDefaultPolicy() = %+v, want tools only", p)
	}
	catalog := map[string]agenttools.Tool{}
	for _, tool := range agenttools.Catalog(agenttools.AllOptions) {
		catalog[tool.Name] = tool
	}
	for _, tool := range p.Tools {
		if tool.Mode != api.AgentCapabilityAllow {
			t.Errorf("%s: mode %s, want allow", tool.Name, tool.Mode)
		}
		if tool.Name == api.AgentCapabilityWebFetch {
			continue
		}
		c, ok := catalog[tool.Name]
		if !ok || c.Sensitive || c.Class != agenttools.ClassCall {
			t.Errorf("%s: in catalog %v, sensitive %v, class %s; want a call-class tool that only reads", tool.Name, ok, c.Sensitive, c.Class)
		}
	}
	if agents.PresetDefaultPolicy() == p {
		t.Error("PresetDefaultPolicy returns a shared value; a caller could change every version's default")
	}
}
