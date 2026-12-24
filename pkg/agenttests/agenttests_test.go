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
