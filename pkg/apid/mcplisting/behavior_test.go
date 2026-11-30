package mcplisting

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcphosting"
	"github.com/onebox-faas/faas/pkg/state"
)

func behaviorContract(t *testing.T, readOnly bool) json.RawMessage {
	t.Helper()
	tool := mcphosting.Tool{Name: "search", InputSchema: map[string]any{"type": "object"}}
	if readOnly {
		tool.Annotations = json.RawMessage(`{"readOnlyHint":true}`)
	}
	contract, err := mcphosting.NewCatalogContract(mcphosting.ProtocolVersion, mcphosting.Catalog{Tools: []mcphosting.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := mcphosting.MarshalContract(contract)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

const searchChecks = `{"version":1,"cases":[{"name":"finds","kind":"tool","target":"search","arguments":{"q":"x"},"expected_result":{"structuredContent":{"count":3}}}]}`

// adr: 20261129075023 — publish validates behavior checks against the
// contract, stores them canonically, keeps them on a republish that sends
// none, re-validates kept checks and drops them on request.
func TestApplyBehaviorChecks(t *testing.T) {
	readOnly := state.MCPListing{Contract: behaviorContract(t, true)}
	stored, p := ApplyBehaviorChecks(api.PutMCPListingRequest{BehaviorChecks: json.RawMessage(searchChecks)}, readOnly, nil)
	if p != nil {
		t.Fatal(p.Detail)
	}
	if len(stored.BehaviorChecksSHA256) != 64 || !strings.Contains(string(stored.BehaviorChecks), `"match":"subset"`) {
		t.Fatalf("stored = %s %s", stored.BehaviorChecks, stored.BehaviorChecksSHA256)
	}

	kept, p := ApplyBehaviorChecks(api.PutMCPListingRequest{}, readOnly, &stored)
	if p != nil || kept.BehaviorChecksSHA256 != stored.BehaviorChecksSHA256 {
		t.Fatalf("republish without checks: %+v %v", kept.BehaviorChecksSHA256, p)
	}
	nullKept, p := ApplyBehaviorChecks(api.PutMCPListingRequest{BehaviorChecks: json.RawMessage(" null ")}, readOnly, &stored)
	if p != nil || nullKept.BehaviorChecksSHA256 != stored.BehaviorChecksSHA256 {
		t.Fatalf("republish with null checks: %+v %v", nullKept.BehaviorChecksSHA256, p)
	}
	if _, p := ApplyBehaviorChecks(api.PutMCPListingRequest{BehaviorChecks: json.RawMessage("null"), DropBehaviorChecks: true}, readOnly, &stored); p != nil {
		t.Fatalf("null with drop: %v", p.Detail)
	}
	dropped, p := ApplyBehaviorChecks(api.PutMCPListingRequest{DropBehaviorChecks: true}, readOnly, &stored)
	if p != nil || dropped.BehaviorChecks != nil || dropped.BehaviorChecksSHA256 != "" {
		t.Fatalf("drop: %+v %v", dropped, p)
	}

	for name, tc := range map[string]struct {
		req     api.PutMCPListingRequest
		listing state.MCPListing
		prev    *state.MCPListing
		want    string
	}{
		"exclusive":             {api.PutMCPListingRequest{BehaviorChecks: json.RawMessage(searchChecks), DropBehaviorChecks: true}, readOnly, nil, "exclusive"},
		"needs a contract":      {api.PutMCPListingRequest{BehaviorChecks: json.RawMessage(searchChecks)}, state.MCPListing{}, nil, "tool contract"},
		"not read-only":         {api.PutMCPListingRequest{BehaviorChecks: json.RawMessage(searchChecks)}, state.MCPListing{Contract: behaviorContract(t, false)}, nil, "readOnlyHint"},
		"invalid":               {api.PutMCPListingRequest{BehaviorChecks: json.RawMessage(`{"version":2,"cases":[]}`)}, readOnly, nil, "behavior_checks"},
		"kept no longer fits":   {api.PutMCPListingRequest{}, state.MCPListing{Contract: behaviorContract(t, false)}, &stored, "stored behavior checks no longer fit"},
		"kept without contract": {api.PutMCPListingRequest{}, state.MCPListing{}, &stored, "drop_behavior_checks"},
	} {
		if _, p := ApplyBehaviorChecks(tc.req, tc.listing, tc.prev); p == nil || !strings.Contains(p.Detail, tc.want) {
			t.Errorf("%s: problem = %+v, want %q", name, p, tc.want)
		}
	}
}
