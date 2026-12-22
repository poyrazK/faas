package agents_test

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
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
		{"unknown taint mode", "pro", `{"taint_mode":"allow"}`, http.StatusBadRequest, api.CodeValidation, nil},
		{"sensitive names a tool the policy leaves out", "pro", `{"sensitive":["web_fetch"]}`, http.StatusBadRequest, api.CodeValidation, nil},
		{"taint mode and sensitive tools", "pro", `{"tools":[{"name":"web_fetch","mode":"allow"}],"sensitive":["web_fetch"],"taint_mode":"deny"}`, http.StatusCreated, "",
			&api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "web_fetch", Mode: "allow"}}, Sensitive: []string{"web_fetch"}, TaintMode: "deny"}},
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

// adr: 20261027090016 amendment 4 rollout step 7 — the first version of a
// preset agent created without a capability policy stores the default, with
// the tools the operator switched on and a bounded budget; an empty policy,
// an image agent, a later version and an operator who named no tools store
// none.
func TestCreateAgentPresetDefaultPolicy(t *testing.T) {
	tools := []string{api.AgentCapabilityBrowse}
	for _, tc := range []struct {
		name, body string
		tools      []string
		version    bool
		want       *api.AgentCapabilityPolicy
	}{
		{"preset without policy", `{"name":"t","harness":{"preset":"claude-code"},"prompt_template":"p"}`, tools, false,
			&api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityBrowse, Mode: api.AgentCapabilityAllow}},
				Budgets: &api.AgentCapabilityBudgets{ToolCalls: api.AgentPresetDefaultToolCalls}}},
		{"no tools switched on", `{"name":"t","harness":{"preset":"claude-code"},"prompt_template":"p"}`, nil, false, nil},
		{"preset with empty policy", `{"name":"t","harness":{"preset":"codex"},"prompt_template":"p","capability_policy":{}}`, tools, false, nil},
		{"image without policy", `{"name":"t","harness":{"image":"ghcr.io/acme/agent:1","run":["agent"]},"prompt_template":"p"}`, tools, false, nil},
		{"later version without policy", `{"harness":{"preset":"codex"},"prompt_template":"p"}`, tools, true, nil},
	} {
		store := &fakeStore{}
		h := newHandler(store)
		h.PresetDefaultTools = tc.tools
		route, target, path := h.CreateAgent, "/v1/agents", map[string]string(nil)
		if tc.version {
			route, target, path = h.CreateVersion, "/v1/agents/t/versions", map[string]string{"agent": "t"}
		}
		rec := serve(route, api.Plan("pro"), http.MethodPost, target, tc.body, path)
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
// tool it may allow is web_fetch or a call-class catalog tool that is not
// sensitive, and its budget is under every paid plan's ceiling.
func TestPresetDefaultPolicyIsReadOnlyWeb(t *testing.T) {
	p := agents.PresetDefaultPolicy(agents.PresetDefaultTools)
	if len(p.Sensitive) > 0 || p.TaintMode != "" || len(p.Web) > 0 || len(p.Data) > 0 || len(p.Tools) != len(agents.PresetDefaultTools) {
		t.Fatalf("PresetDefaultPolicy() = %+v, want tools and a budget only", p)
	}
	if p.Budgets == nil || p.Budgets.ToolCalls != api.AgentPresetDefaultToolCalls || api.AgentPresetDefaultToolCalls > api.AgentToolCallsPerRunMax[1] {
		t.Fatalf("budget %+v, want %d under every paid plan's ceiling", p.Budgets, api.AgentPresetDefaultToolCalls)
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
	if agents.PresetDefaultPolicy(nil) != nil {
		t.Error("PresetDefaultPolicy(nil) is a policy; with no tools switched on there is no default")
	}
}

// TestParsePresetDefaultTools: the operator names only read-only default
// tools; anything else stops apid at start.
func TestParsePresetDefaultTools(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
		ok   bool
	}{
		{"", nil, true},
		{" gregale_browse , web_fetch,gregale_browse", []string{"gregale_browse", "web_fetch"}, true},
		{"gregale_browser", nil, false},
		{"web_fetch,gregale_sandbox", nil, false},
	} {
		got, err := agents.ParsePresetDefaultTools(tc.in)
		if (err == nil) != tc.ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParsePresetDefaultTools(%q) = %v, %v; want %v, ok %v", tc.in, got, err, tc.want, tc.ok)
		}
	}
}

// adr: 20261027090016 amendment 4 rollout step 7 — a new version that names
// no capability policy keeps the latest version's, so changing a prompt
// never adds or removes a run's tools; one that names a policy sets it.
func TestCreateVersionKeepsTheLatestPolicy(t *testing.T) {
	browse := &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityBrowse, Mode: api.AgentCapabilityAllow}},
		Budgets: &api.AgentCapabilityBudgets{ToolCalls: api.AgentPresetDefaultToolCalls}}
	fetch := &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityAllow}}}
	for _, tc := range []struct {
		name   string
		latest *api.AgentCapabilityPolicy
		policy string
		want   *api.AgentCapabilityPolicy
	}{
		{"latest has the default", browse, "", browse},
		{"latest is models only", nil, "", nil},
		{"named policy replaces it", browse, `,"capability_policy":{"tools":[{"name":"web_fetch","mode":"allow"}]}`, fetch},
		{"empty policy drops it", browse, `,"capability_policy":{}`, nil},
	} {
		store := &fakeStore{latest: agentstore.VersionSpec{CapabilityPolicy: tc.latest}}
		h := newHandler(store)
		h.PresetDefaultTools = agents.PresetDefaultTools
		rec := serve(h.CreateVersion, api.Plan("pro"), http.MethodPost, "/v1/agents/t/versions",
			`{"harness":{"preset":"codex"},"prompt_template":"p2"`+tc.policy+`}`, map[string]string{"agent": "t"})
		if rec.Code != http.StatusCreated {
			t.Errorf("%s: status %d: %s", tc.name, rec.Code, rec.Body)
			continue
		}
		if !reflect.DeepEqual(store.spec.CapabilityPolicy, tc.want) {
			t.Errorf("%s: stored policy %+v, want %+v", tc.name, store.spec.CapabilityPolicy, tc.want)
		}
	}
}

// adr: 20261027090016 amendment 4 rollout step 7 — a preset version without
// a policy reads back as capability_policy {}, so its body sent to create a
// new agent keeps models only instead of taking the default.
func TestPresetVersionWithoutPolicyReadsBackEmpty(t *testing.T) {
	store := &fakeStore{}
	h := newHandler(store)
	h.PresetDefaultTools = agents.PresetDefaultTools
	rec := serve(h.CreateAgent, api.Plan("pro"), http.MethodPost, "/v1/agents",
		`{"name":"t","harness":{"preset":"codex"},"prompt_template":"p","capability_policy":{}}`, nil)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"capability_policy":{}`) {
		t.Fatalf("status %d, body %s; want capability_policy {}", rec.Code, rec.Body)
	}
	image := serve(h.CreateAgent, api.Plan("pro"), http.MethodPost, "/v1/agents",
		`{"name":"i","harness":{"image":"ghcr.io/acme/agent:1","run":["agent"]},"prompt_template":"p"}`, nil)
	if strings.Contains(image.Body.String(), "capability_policy") {
		t.Errorf("image version body %s names a policy; it gets no default to opt out of", image.Body)
	}
}
