package agenttools

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func connectionPolicy(trusted bool, taintMode string, tools ...api.AgentConnectionTool) *api.AgentCapabilityPolicy {
	return &api.AgentCapabilityPolicy{TaintMode: taintMode, Data: &api.AgentCapabilityData{
		Connections: []api.AgentConnection{{Name: "billing", Trusted: trusted, Tools: tools}}}}
}

func TestConnectionCallMode(t *testing.T) {
	read := api.AgentConnectionTool{Name: "act", ReadOnly: true}
	write := api.AgentConnectionTool{Name: "act"}
	allowed := api.AgentConnectionTool{Name: "act", Mode: api.AgentCapabilityAllow}
	for _, tc := range []struct {
		name, taintMode string
		tool            api.AgentConnectionTool
		tainted         bool
		mode            string
		byTaint, holds  bool
	}{
		{"read-only is allowed", "", read, false, api.AgentCapabilityAllow, false, false},
		{"read-only stays allowed under taint", "", read, true, api.AgentCapabilityAllow, false, false},
		{"a write waits by default", "", write, false, api.AgentCapabilityApprove, false, true},
		{"an allowed write", "", allowed, false, api.AgentCapabilityAllow, false, true},
		{"an allowed write waits under taint", "", allowed, true, api.AgentCapabilityApprove, true, true},
		{"an allowed write is refused under taint_mode deny", api.AgentCapabilityDeny, allowed, true, api.AgentCapabilityDeny, true, false},
		{"denied", "", api.AgentConnectionTool{Name: "act", ReadOnly: true, Mode: api.AgentCapabilityDeny}, false, api.AgentCapabilityDeny, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := connectionPolicy(true, tc.taintMode, tc.tool)
			// A write named close is still a write: only sessions close.
			mode, byTaint := CallMode(p, "billing__act", json.RawMessage(`{"action":"close"}`), tc.tainted)
			if mode != tc.mode || byTaint != tc.byTaint {
				t.Errorf("CallMode = %s, %v", mode, byTaint)
			}
			if got := HoldsApprovals(p); got != tc.holds {
				t.Errorf("HoldsApprovals = %v", got)
			}
		})
	}
	p := connectionPolicy(false, "", read)
	p.Sensitive = []string{"billing__act"}
	if mode, byTaint := CallMode(p, "billing__act", nil, true); mode != api.AgentCapabilityApprove || !byTaint {
		t.Errorf("a read-only tool named sensitive: %s, %v", mode, byTaint)
	}
}

func TestConnectionTaints(t *testing.T) {
	tool := api.AgentConnectionTool{Name: "act", ReadOnly: true}
	if !Taints(connectionPolicy(false, "", tool), "billing__act", nil) {
		t.Error("an untrusted connection's result must taint")
	}
	if Taints(connectionPolicy(true, "", tool), "billing__act", nil) {
		t.Error("a trusted connection's result must not taint")
	}
}
