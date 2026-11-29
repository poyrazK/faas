package api

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Ephemeral sandbox session shapes (ADR-20261128180407 §3). By default an
// ephemeral session's RAM is capped by AgentRunRAMMBMax and its vCPUs are the
// plan's AgentRunVCPUMax, which agent runs share. The operator's runtime
// config key sandbox_ephemeral_shape can raise both per plan without a
// release; while it is disabled, admission is exactly the default.

// SandboxEphemeralShape is one plan's ephemeral session caps. Enabled false
// means the defaults apply and a create may not name vcpu.
type SandboxEphemeralShape struct {
	Enabled  bool
	RAMMBMax int
	VCPUMax  int
	// overridden: the caps are the operator's override, not the defaults.
	overridden bool
}

// RAMLimitName names the RAM cap in a limit error: AgentRunRAMMBMax, or the
// operator's runtime config key once it overrides the plan.
func (s SandboxEphemeralShape) RAMLimitName() string {
	if s.overridden {
		return SandboxEphemeralShapeKey + ".ram_mb"
	}
	return "AgentRunRAMMBMax"
}

// VCPULimitName names the vCPU cap in a limit error, as RAMLimitName does.
func (s SandboxEphemeralShape) VCPULimitName() string {
	if s.overridden {
		return SandboxEphemeralShapeKey + ".vcpu"
	}
	return "AgentRunVCPUMax"
}

// SandboxEphemeralShapeKey is the runtime config key that holds the policy.
const SandboxEphemeralShapeKey = "sandbox_ephemeral_shape"

// SandboxEphemeralShapePlan is one plan's override in the policy.
type SandboxEphemeralShapePlan struct {
	RAMMB int `json:"ram_mb"`
	VCPU  int `json:"vcpu"`
}

// SandboxEphemeralShapePolicy is sandbox_ephemeral_shape's value, such as
// {"enabled": true, "plans": {"pro": {"ram_mb": 8192, "vcpu": 4}}}. A plan left
// out keeps its defaults.
type SandboxEphemeralShapePolicy struct {
	Enabled bool                               `json:"enabled"`
	Plans   map[Plan]SandboxEphemeralShapePlan `json:"plans"`
}

// SandboxEphemeralShapeDefaultJSON is the runtime-config default: disabled,
// no overrides.
func SandboxEphemeralShapeDefaultJSON() json.RawMessage {
	return json.RawMessage(`{"enabled":false,"plans":{}}`)
}

// ParseSandboxEphemeralShapePolicy reads and bounds the operator's policy.
// Each override's ram_mb is a multiple of AgentRunRAMMBMin up to
// SandboxEphemeralRAMMBBound and its vcpu is 1 to SandboxEphemeralVCPUBound.
func ParseSandboxEphemeralShapePolicy(raw json.RawMessage) (SandboxEphemeralShapePolicy, error) {
	var p SandboxEphemeralShapePolicy
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return SandboxEphemeralShapePolicy{}, fmt.Errorf(
			`sandbox ephemeral shape must look like {"enabled": true, "plans": {"pro": {"ram_mb": 8192, "vcpu": 4}}}: %w`, err)
	}
	for plan, s := range p.Plans {
		if !knownPlan(plan) {
			return SandboxEphemeralShapePolicy{}, fmt.Errorf("unknown plan %q; use %s", plan, joinPlans())
		}
		if s.RAMMB < AgentRunRAMMBMin || s.RAMMB%AgentRunRAMMBMin != 0 || s.RAMMB > SandboxEphemeralRAMMBBound {
			return SandboxEphemeralShapePolicy{}, fmt.Errorf("plan %q: ram_mb must be a multiple of %d from %d to %d; got %d",
				plan, AgentRunRAMMBMin, AgentRunRAMMBMin, SandboxEphemeralRAMMBBound, s.RAMMB)
		}
		if s.VCPU < 1 || s.VCPU > SandboxEphemeralVCPUBound {
			return SandboxEphemeralShapePolicy{}, fmt.Errorf("plan %q: vcpu must be from 1 to %d; got %d",
				plan, SandboxEphemeralVCPUBound, s.VCPU)
		}
	}
	return p, nil
}

// For is plan's caps under the policy: the override when the policy is
// enabled and names the plan, otherwise the defaults.
func (p SandboxEphemeralShapePolicy) For(plan Plan) SandboxEphemeralShape {
	return SandboxEphemeralShapeFor(plan, p.Enabled, p.Plans[plan])
}

// SandboxEphemeralShapeFor builds a plan's caps: the defaults, replaced by
// override when enabled and the override is set.
func SandboxEphemeralShapeFor(plan Plan, enabled bool, override SandboxEphemeralShapePlan) SandboxEphemeralShape {
	idx := plan.PlanIndex()
	shape := SandboxEphemeralShape{Enabled: enabled, RAMMBMax: AgentRunRAMMBMax[idx], VCPUMax: AgentRunVCPUMax[idx]}
	if enabled && override.RAMMB > 0 {
		shape.RAMMBMax, shape.VCPUMax, shape.overridden = override.RAMMB, override.VCPU, true
	}
	return shape
}
