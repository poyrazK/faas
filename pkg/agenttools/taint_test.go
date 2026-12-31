package agenttools

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func taintPolicy(taintMode, mode string, sensitive ...string) *api.AgentCapabilityPolicy {
	p := &api.AgentCapabilityPolicy{TaintMode: taintMode, Sensitive: sensitive}
	for _, name := range []string{"web_fetch", NameBrowse, NameBrowser, NameSandbox, NameDesktop} {
		p.Tools = append(p.Tools, api.AgentCapabilityTool{Name: name, Mode: mode})
	}
	return p
}

// adr: 20261027090016 §4
func TestCallMode(t *testing.T) {
	const allow, approve, deny = api.AgentCapabilityAllow, api.AgentCapabilityApprove, api.AgentCapabilityDeny
	for _, tc := range []struct {
		name    string
		policy  *api.AgentCapabilityPolicy
		tool    string
		args    string
		tainted bool
		want    string
		byTaint bool
	}{
		{"untainted click", taintPolicy("", allow), NameBrowser, `{"action":"click"}`, false, allow, false},
		{"tainted click", taintPolicy("", allow), NameBrowser, `{"action":"click"}`, true, approve, true},
		{"tainted click, deny", taintPolicy(deny, allow), NameBrowser, `{"action":"click"}`, true, deny, true},
		{"deny beats approve mode", taintPolicy(deny, approve), NameBrowser, `{"action":"click"}`, true, deny, true},
		{"approve mode stays the policy's", taintPolicy("", approve), NameBrowser, `{"action":"click"}`, true, approve, false},
		{"tainted snapshot", taintPolicy(deny, allow), NameBrowser, `{"action":"snapshot"}`, true, allow, false},
		{"a snapshot that answers a dialog", taintPolicy("", allow), NameBrowser, `{"action":"snapshot","dialog":{"accept":true}}`, true, approve, true},
		{"an open that accepts every dialog", taintPolicy("", allow), NameBrowser, `{"action":"open","dialogs":"accept"}`, true, approve, true},
		{"the same open, deny", taintPolicy(deny, allow), NameBrowser, `{"action":"open","dialogs":"accept"}`, true, deny, true},
		{"the same open, untainted", taintPolicy("", allow), NameBrowser, `{"action":"open","dialogs":"accept"}`, false, allow, false},
		{"an open that dismisses every dialog", taintPolicy("", allow), NameBrowser, `{"action":"open","dialogs":"dismiss"}`, true, allow, false},
		{"a repeated key", taintPolicy("", allow), NameBrowser, `{"action":"snapshot","Action":"click"}`, true, approve, true},
		{"an unknown action", taintPolicy("", allow), NameBrowser, `{"action":"teleport"}`, true, approve, true},
		{"arguments that do not parse", taintPolicy("", allow), NameSandbox, `{"action":7}`, true, approve, true},
		{"tainted exec", taintPolicy("", allow), NameSandbox, `{"action":"exec"}`, true, approve, true},
		{"tainted read_file", taintPolicy("", allow), NameSandbox, `{"action":"read_file"}`, true, allow, false},
		{"tainted type", taintPolicy("", allow), NameDesktop, `{"action":"type"}`, true, approve, true},
		{"tainted web_fetch", taintPolicy("", allow), "web_fetch", `{"url":"https://example.com"}`, true, allow, false},
		{"web_fetch named sensitive", taintPolicy("", allow, "web_fetch"), "web_fetch", `{"url":"https://example.com"}`, true, approve, true},
		{"a named tool's reads", taintPolicy("", allow, NameBrowser), NameBrowser, `{"action":"snapshot"}`, true, approve, true},
		{"a named tool's close", taintPolicy(deny, allow, NameBrowser), NameBrowser, `{"action":"close"}`, true, allow, false},
		{"no policy", nil, NameBrowser, `{"action":"click"}`, true, deny, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, byTaint := callMode(tc.policy, tc.tool, json.RawMessage(tc.args), tc.tainted)
			if got != tc.want || byTaint != tc.byTaint {
				t.Errorf("mode %s, by taint %v; want %s, %v", got, byTaint, tc.want, tc.byTaint)
			}
		})
	}
}

func TestTaints(t *testing.T) {
	for _, tc := range []struct {
		tool, args string
		want       bool
	}{
		{"web_fetch", `{}`, true},
		{"web_search", `{}`, true},
		{NameBrowse, `{}`, true},
		{NameBrowser, `{"action":"open"}`, true},
		{NameBrowser, `{"action":"close"}`, false},
		{NameDesktop, `{"action":"open"}`, false},
		{NameDesktop, `{"action":"screenshot"}`, true},
		{NameSandbox, `{"action":"open","network":"web"}`, true},
		{NameSandbox, `{"action":"open"}`, false},
		{NameSandbox, `{"action":"exec"}`, false},
		{NameSandbox, `[`, true},
	} {
		if got := Taints(nil, tc.tool, json.RawMessage(tc.args)); got != tc.want {
			t.Errorf("Taints(%s, %s) = %v", tc.tool, tc.args, got)
		}
	}
}

// Every sensitive catalog tool has its reading actions declared, and names
// only actions the tool has: a renamed action must not turn into a hole or
// a dead entry.
func TestTaintReadsMatchTheCatalog(t *testing.T) {
	all := Options{BrowserExtract: true, BrowserFormActions: true,
		Desktop: DesktopOptions{Steps: true, Text: true, ChooseFile: true, Help: true, TypeSecret: true}}
	for _, tool := range Catalog(all) {
		reads, ok := taintReads[tool.Name]
		if tool.Class == ClassCall && tool.Sensitive != ok {
			t.Errorf("%s: sensitive=%v, but taintReads lists it: %v", tool.Name, tool.Sensitive, ok)
		}
		for _, action := range reads {
			if !slices.Contains(tool.Actions, action) {
				t.Errorf("%s has no action %s", tool.Name, action)
			}
		}
	}
}

func TestHoldsApprovals(t *testing.T) {
	webOnly := &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "web_fetch", Mode: api.AgentCapabilityAllow}}}
	for name, tc := range map[string]struct {
		policy *api.AgentCapabilityPolicy
		want   bool
	}{
		"none": {nil, false}, "read-only web": {webOnly, false},
		"approve mode":              {taintPolicy("", api.AgentCapabilityApprove), true},
		"allowed sensitive tools":   {taintPolicy("", api.AgentCapabilityAllow), true},
		"taint refuses, never asks": {taintPolicy(api.AgentCapabilityDeny, api.AgentCapabilityAllow), false},
	} {
		if got := HoldsApprovals(tc.policy); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// adr: 20261224110000 — only a call known to read lets a lost run restart.
func TestReadsOnly(t *testing.T) {
	policy := &api.AgentCapabilityPolicy{Sensitive: []string{api.AgentCapabilityWebSearch},
		Data: &api.AgentCapabilityData{Connections: []api.AgentConnection{{Name: "crm", Tools: []api.AgentConnectionTool{
			{Name: "find", ReadOnly: true}, {Name: "update"}}}}}}
	for _, tc := range []struct {
		tool, args string
		want       bool
	}{
		{api.AgentCapabilityWebFetch, `{"url":"https://example.com"}`, true},
		{api.AgentCapabilityWebSearch, `{"query":"x"}`, false}, // the policy names it sensitive
		{NameBrowse, `{}`, true},
		{NameBrowser, `{"action":"snapshot"}`, true},
		{NameBrowser, `{"action":"click"}`, false},
		{NameBrowser, `{"action":"open","dialogs":"dismiss"}`, true},
		{NameBrowser, `{"action":"open","dialogs":"accept"}`, false},
		{NameBrowser, `{"action":"snapshot","dialog":{"accept":true}}`, false},
		{NameSandbox, `{"action":"read_file"}`, true},
		{NameSandbox, `{"action":"exec"}`, false},
		{NameDesktop, `not json`, false},
		{NameTask, `{}`, false},
		{"unknown_tool", `{}`, false},
		{"crm" + api.AgentConnectionToolSeparator + "find", `{}`, true},
		{"crm" + api.AgentConnectionToolSeparator + "update", `{}`, false},
		{"other" + api.AgentConnectionToolSeparator + "find", `{}`, false}, // a connection the policy does not hold
	} {
		if got := ReadsOnly(policy, tc.tool, json.RawMessage(tc.args)); got != tc.want {
			t.Errorf("ReadsOnly(%s, %s) = %v, want %v", tc.tool, tc.args, got, tc.want)
		}
	}
}

// callMode is the mode of a call, and whether taint decided it.
func callMode(policy *api.AgentCapabilityPolicy, tool string, raw json.RawMessage, tainted bool) (string, bool) {
	d := DecideCall(policy, tool, raw, tainted)
	return d.Mode, d.Reason == api.AgentRunApprovalReasonTaint
}

// adr: 20261231203032 — the customer's purchase policy decides what paid_fetch
// may do after outside content, unless the version is stricter.
func TestPaidFetchTaint(t *testing.T) {
	policy := func(taintMode string, sensitive ...string) *api.AgentCapabilityPolicy {
		return &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityPaidFetch, Mode: api.AgentCapabilityAllow}},
			TaintMode: taintMode, Sensitive: sensitive}
	}
	args := json.RawMessage(`{"url":"https://example.com"}`)
	for _, tc := range []struct {
		policy *api.AgentCapabilityPolicy
		want   string
		holds  bool
	}{
		{policy(""), api.AgentCapabilityAllow, false},
		{policy(api.AgentCapabilityDeny), api.AgentCapabilityDeny, false},
		{policy("", api.AgentCapabilityPaidFetch), api.AgentCapabilityApprove, true},
	} {
		if mode, _ := callMode(tc.policy, api.AgentCapabilityPaidFetch, args, true); mode != tc.want {
			t.Errorf("after outside content: %s, want %s", mode, tc.want)
		}
		if got := MayHoldForTaint(tc.policy, api.AgentCapabilityPaidFetch); got != tc.holds {
			t.Errorf("may hold: %v, want %v", got, tc.holds)
		}
	}
	if !Taints(policy(""), api.AgentCapabilityPaidFetch, args) || ReadsOnly(policy(""), api.AgentCapabilityPaidFetch, args) {
		t.Error("what paid_fetch returns is outside content, and calling it acts")
	}
}
