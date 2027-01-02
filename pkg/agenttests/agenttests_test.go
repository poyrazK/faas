// adr: 20261223120000
package agenttests

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEvaluate(t *testing.T) {
	yes, no := true, false
	const result = `{"verdict":"needs_work","score":1.0,"labels":["bug","ui"],"nested":{"n":null}}`
	for name, tc := range map[string]struct {
		expect api.AgentTestExpect
		result string
		fails  bool
	}{
		"equal string":           {expect: api.AgentTestExpect{Pointer: "/verdict", Equals: json.RawMessage(`"needs_work"`)}},
		"equal number":           {expect: api.AgentTestExpect{Pointer: "/score", Equals: json.RawMessage(`1`)}},
		"other value":            {expect: api.AgentTestExpect{Pointer: "/verdict", Equals: json.RawMessage(`"ok"`)}, fails: true},
		"equals on nothing":      {expect: api.AgentTestExpect{Pointer: "/gone", Equals: json.RawMessage(`1`)}, fails: true},
		"text in a string":       {expect: api.AgentTestExpect{Pointer: "/verdict", Contains: "needs"}},
		"item of an array":       {expect: api.AgentTestExpect{Pointer: "/labels", Contains: "ui"}},
		"part of an array item":  {expect: api.AgentTestExpect{Pointer: "/labels", Contains: "bu"}, fails: true},
		"contains on a number":   {expect: api.AgentTestExpect{Pointer: "/score", Contains: "1"}, fails: true},
		"null exists":            {expect: api.AgentTestExpect{Pointer: "/nested/n", Exists: &yes}},
		"absent as expected":     {expect: api.AgentTestExpect{Pointer: "/gone", Exists: &no}},
		"present but should not": {expect: api.AgentTestExpect{Pointer: "/verdict", Exists: &no}, fails: true},
		"no result":              {expect: api.AgentTestExpect{Pointer: "/gone", Exists: &no}, result: " ", fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			raw := tc.result
			if raw == "" {
				raw = result
			}
			if got := Evaluate([]api.AgentTestExpect{tc.expect}, json.RawMessage(raw)); (len(got) > 0) != tc.fails {
				t.Fatalf("failures = %q", got)
			}
		})
	}
	if got := Evaluate(nil, nil); got != nil {
		t.Fatalf("a case without checks passes when its run succeeds: %q", got)
	}
}

// A test run may only read, unless its case says otherwise, and never waits
// for a person.
func TestPolicy(t *testing.T) {
	declared := &api.AgentCapabilityPolicy{Sensitive: []string{api.AgentCapabilityWebFetch}, Data: &api.AgentCapabilityData{},
		Tools: []api.AgentCapabilityTool{
			{Name: api.AgentCapabilityBrowse, Mode: api.AgentCapabilityAllow},
			{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityAllow},
			{Name: api.AgentCapabilitySandbox, Mode: api.AgentCapabilityApprove},
			{Name: api.AgentCapabilityBrowser, Mode: api.AgentCapabilityAllow},
			{Name: api.AgentCapabilityDesktop, Mode: api.AgentCapabilityDeny},
		}}
	modes := func(allow ...string) map[string]string {
		got := Policy(declared, allow)
		if got.Data != nil {
			t.Fatal("a test run kept the data sources")
		}
		out := map[string]string{}
		for _, tool := range got.Tools {
			out[tool.Name] = tool.Mode
		}
		return out
	}
	want := map[string]string{api.AgentCapabilityBrowse: "allow", api.AgentCapabilityWebFetch: "deny", api.AgentCapabilitySandbox: "deny",
		api.AgentCapabilityBrowser: "deny", api.AgentCapabilityDesktop: "deny"}
	if got := modes(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	want[api.AgentCapabilitySandbox] = "allow"
	if got := modes(api.AgentCapabilitySandbox, api.AgentCapabilityDesktop); !reflect.DeepEqual(got, want) {
		t.Fatalf("with allow_tools: got %v, want %v", got, want)
	}
	if declared.Tools[2].Mode != api.AgentCapabilityApprove || declared.Data == nil {
		t.Fatal("the declared policy changed")
	}
	if Policy(nil, nil) != nil {
		t.Fatal("no policy stays none")
	}
}

// A connection's tools follow the same rule: reading stays, acting is allowed
// by name, and a tool the version denies stays denied.
func TestPolicyConnections(t *testing.T) {
	declared := &api.AgentCapabilityPolicy{Sensitive: []string{"billing__export"}, Data: &api.AgentCapabilityData{Connections: []api.AgentConnection{
		{Name: "billing", Integration: "billing-mcp", Trusted: true, Tools: []api.AgentConnectionTool{{Name: "lookup", ReadOnly: true},
			{Name: "export", ReadOnly: true}, {Name: "ask", ReadOnly: true, Mode: api.AgentCapabilityApprove}, {Name: "refund"},
			{Name: "send", Mode: api.AgentCapabilityAllow}, {Name: "drop", Mode: api.AgentCapabilityDeny}}},
		{Name: "tasks", Provider: "linear", Tools: []api.AgentConnectionTool{{Name: "save_issue"}}},
	}}}
	for name, tc := range map[string]struct{ allow, want []string }{
		"reads only":   {want: []string{"billing__lookup"}},
		"allowed acts": {allow: []string{"billing__refund", "billing__drop", "tasks__save_issue"}, want: []string{"billing__lookup", "billing__refund", "tasks__save_issue"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := Policy(declared, tc.allow)
			if listed := got.ListedTools(); !reflect.DeepEqual(listed, tc.want) {
				t.Fatalf("got %v, want %v", listed, tc.want)
			}
			for _, tool := range tc.want {
				if got.Mode(tool) != api.AgentCapabilityAllow {
					t.Errorf("%s has mode %s", tool, got.Mode(tool))
				}
			}
			if c := got.Connections()[0]; c.Integration != "billing-mcp" || !c.Trusted {
				t.Errorf("connection %+v", c)
			}
		})
	}
	if len(declared.Data.Connections[0].Tools) != 6 || declared.Data.Connections[0].Tools[3].Mode != "" {
		t.Fatal("the declared policy changed")
	}
}

// adr: 20261227160000 §2 — caller tools follow the same rule.
func TestPolicyCallerTools(t *testing.T) {
	declared := &api.AgentCapabilityPolicy{Sensitive: []string{"export"}, CallerTools: []api.AgentCallerTool{
		{Name: "find", ReadOnly: true}, {Name: "export", ReadOnly: true}, {Name: "refund"},
		{Name: "ask", ReadOnly: true, Mode: api.AgentCapabilityApprove}, {Name: "off", ReadOnly: true, Mode: api.AgentCapabilityDeny}}}
	names := func(allow ...string) (out []string) {
		for _, tool := range Policy(declared, allow).CallerTools {
			if tool.EffectiveMode() != api.AgentCapabilityAllow {
				t.Errorf("%s would wait for a person", tool.Name)
			}
			out = append(out, tool.Name)
		}
		return out
	}
	if got := names(); !reflect.DeepEqual(got, []string{"find"}) {
		t.Errorf("got %v", got)
	}
	if got := names("refund", "ask", "off"); !reflect.DeepEqual(got, []string{"find", "refund", "ask"}) {
		t.Errorf("with allow_tools: got %v", got)
	}
	if declared.CallerTools[3].Mode != api.AgentCapabilityApprove {
		t.Error("the declared policy changed")
	}
}

// adr: 20261230130000 §5 — a test run only reads the account's own services.
func TestPolicyPrivateAccess(t *testing.T) {
	declared := &api.AgentCapabilityPolicy{Private: &api.AgentPrivateAccess{Apps: []api.AgentPrivateApp{{App: "orders"}},
		Connectors: []api.AgentPrivateConnector{{Connector: "lab", Services: []string{"printer"}, Trusted: true}}}}
	got := Policy(declared, []string{api.AgentCapabilitySandbox}).Private
	if got == nil || len(got.Apps) != 1 || !got.Apps[0].ReadOnly || len(got.Connectors) != 0 || declared.Private.Apps[0].ReadOnly {
		t.Errorf("got %+v from %+v", got, declared.Private)
	}
}

// adr: 20261228090000 — nobody decides in a test run, so its calls never
// wait: rules that refuse stay, those that ask go for a tool the case allows,
// and the policy is marked so that the gateway refuses the rest.
func TestPolicyToolRules(t *testing.T) {
	when := []api.AgentToolCondition{{Argument: "amount", Op: api.AgentToolOpMoreThan, Value: []byte("50")}}
	declared := &api.AgentCapabilityPolicy{
		CallerTools: []api.AgentCallerTool{{Name: "refund"}, {Name: "find", ReadOnly: true, Trusted: true}},
		Rules: []api.AgentToolRule{{Tool: "refund", When: when, Mode: api.AgentCapabilityDeny},
			{Tool: "refund", When: when, Mode: api.AgentCapabilityApprove}, {Tool: "find", When: when, Mode: api.AgentCapabilityApprove}},
		Limits: []api.AgentToolLimit{{Tool: "refund", Calls: 1}, {Tool: "find", Calls: 9, Over: api.AgentCapabilityApprove}}}
	reads := Policy(declared, nil)
	if len(reads.Rules) != 1 || reads.Rules[0].Tool != "find" || len(reads.Limits) != 1 || reads.Limits[0].Tool != "find" || !reads.Unattended {
		t.Fatalf("reads only: %+v", reads)
	}
	acts := Policy(declared, []string{"refund"})
	if len(acts.Rules) != 2 || acts.Rules[0].Mode != api.AgentCapabilityDeny || acts.Rules[1].Tool != "find" || len(acts.Limits) != 2 || !acts.Unattended {
		t.Fatalf("with refund: %+v", acts)
	}
	if len(declared.Rules) != 3 || len(declared.Limits) != 2 || declared.Unattended {
		t.Fatal("the declared policy changed")
	}
	if Policy(&api.AgentCapabilityPolicy{CallerTools: declared.CallerTools}, nil).Unattended {
		t.Fatal("a policy without rules is marked")
	}
}

// adr: 20261226200000 §5 — the agent's own tools: a test run only reads unless
// its case names a tool, and a dev run also keeps those a person decides on.
func TestPolicyCodeTools(t *testing.T) {
	declared := &api.AgentCapabilityPolicy{CodeTools: []api.AgentCodeTool{{Name: "find", ReadOnly: true}, {Name: "refund"},
		{Name: "send", Mode: api.AgentCapabilityApprove}}}
	names := func(p *api.AgentCapabilityPolicy) []string { return p.ListedTools() }
	for _, tc := range []struct {
		name string
		got  *api.AgentCapabilityPolicy
		want []string
	}{
		{"test", Policy(declared, nil), []string{"find"}},
		{"test with names", Policy(declared, []string{"refund", "send"}), []string{"find", "refund", "send"}},
		{"dev", DevPolicy(declared, nil), []string{"find", "send"}},
		{"dev with names", DevPolicy(declared, []string{"refund"}), []string{"find", "refund", "send"}},
	} {
		if !reflect.DeepEqual(names(tc.got), tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, names(tc.got), tc.want)
		}
	}
	if Policy(declared, []string{"send"}).Mode("send") != api.AgentCapabilityAllow || DevPolicy(declared, nil).Mode("send") != api.AgentCapabilityApprove {
		t.Error("only a test run must not wait for a person")
	}
	if len(declared.CodeTools) != 3 || DevPolicy(nil, nil) != nil {
		t.Error("the declared policy changed")
	}
}
