package api_test

// adr: 20261128180407 §3 — sandbox_ephemeral_shape is bounded, defaults to
// disabled, and leaves a plan it does not name at the agent-run caps.

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxEphemeralShapePolicy(t *testing.T) {
	def, err := api.ParseSandboxEphemeralShapePolicy(api.SandboxEphemeralShapeDefaultJSON())
	if err != nil {
		t.Fatal(err)
	}
	for _, plan := range api.Plans {
		idx := plan.PlanIndex()
		want := api.SandboxEphemeralShape{RAMMBMax: api.AgentRunRAMMBMax[idx], VCPUMax: api.AgentRunVCPUMax[idx]}
		if got := def.For(plan); got != want {
			t.Fatalf("default %s = %+v, want %+v", plan, got, want)
		}
	}

	p, err := api.ParseSandboxEphemeralShapePolicy([]byte(`{"enabled":true,"plans":{"scale":{"ram_mb":16384,"vcpu":8}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := p.For(api.PlanScale); got != (api.SandboxEphemeralShape{Enabled: true, RAMMBMax: 16384, VCPUMax: 8}) {
		t.Fatalf("scale = %+v", got)
	}
	hobby := api.PlanHobby.PlanIndex()
	if got := p.For(api.PlanHobby); got != (api.SandboxEphemeralShape{Enabled: true, RAMMBMax: api.AgentRunRAMMBMax[hobby], VCPUMax: api.AgentRunVCPUMax[hobby]}) {
		t.Fatalf("hobby = %+v", got)
	}

	for _, bad := range []string{
		`[]`,
		`{"enabled":true,"plans":{"gold":{"ram_mb":1024,"vcpu":1}}}`,
		`{"enabled":true,"plans":{"pro":{"ram_mb":1000,"vcpu":1}}}`,
		`{"enabled":true,"plans":{"pro":{"ram_mb":32768,"vcpu":1}}}`,
		`{"enabled":true,"plans":{"pro":{"ram_mb":1024,"vcpu":0}}}`,
		`{"enabled":true,"plans":{"pro":{"ram_mb":1024,"vcpu":9}}}`,
		`{"enabled":true,"plan":{}}`,
	} {
		if _, err := api.ParseSandboxEphemeralShapePolicy([]byte(bad)); err == nil {
			t.Fatalf("%s parsed", bad)
		}
	}
}
