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
	// A limit error names the operator's key for an overridden plan and the
	// limits.go cap otherwise.
	if got := p.For(api.PlanScale); !got.Enabled || got.RAMMBMax != 16384 || got.VCPUMax != 8 ||
		got.RAMLimitName() != "sandbox_ephemeral_shape.ram_mb" || got.VCPULimitName() != "sandbox_ephemeral_shape.vcpu" {
		t.Fatalf("scale = %+v", got)
	}
	hobby := api.PlanHobby.PlanIndex()
	if got := p.For(api.PlanHobby); !got.Enabled || got.RAMMBMax != api.AgentRunRAMMBMax[hobby] || got.VCPUMax != api.AgentRunVCPUMax[hobby] ||
		got.RAMLimitName() != "AgentRunRAMMBMax" || got.VCPULimitName() != "AgentRunVCPUMax" {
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
