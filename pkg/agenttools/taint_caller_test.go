package agenttools

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261227160000 §2 — a caller tool that writes waits once the run read
// untrusted content; its own results are untrusted unless marked trusted.
func TestCallerToolTaint(t *testing.T) {
	for _, tc := range []struct {
		name          string
		tool          api.AgentCallerTool
		tainted       bool
		mode          string
		byTaint       bool
		taints, reads bool
	}{
		{"a write runs", api.AgentCallerTool{}, false, api.AgentCapabilityAllow, false, true, false},
		{"a write waits under taint", api.AgentCallerTool{}, true, api.AgentCapabilityApprove, true, true, false},
		{"a read never waits", api.AgentCallerTool{ReadOnly: true}, true, api.AgentCapabilityAllow, false, true, true},
		{"trusted results", api.AgentCallerTool{ReadOnly: true, Trusted: true}, false, api.AgentCapabilityAllow, false, false, true},
		{"approve", api.AgentCallerTool{ReadOnly: true, Mode: api.AgentCapabilityApprove}, false, api.AgentCapabilityApprove, false, true, true},
		{"deny", api.AgentCallerTool{Mode: api.AgentCapabilityDeny}, false, api.AgentCapabilityDeny, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.tool.Name = "act"
			p := &api.AgentCapabilityPolicy{CallerTools: []api.AgentCallerTool{tc.tool}}
			if mode, byTaint := callMode(p, "act", nil, tc.tainted); mode != tc.mode || byTaint != tc.byTaint {
				t.Errorf("CallMode = %s, %v", mode, byTaint)
			}
			if got := Taints(p, "act", nil); got != tc.taints {
				t.Errorf("Taints = %v", got)
			}
			if got := ReadsOnly(p, "act", nil); got != tc.reads {
				t.Errorf("ReadsOnly = %v", got)
			}
		})
	}
}
