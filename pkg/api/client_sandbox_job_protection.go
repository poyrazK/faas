package api

import (
	"context"
	"net/http"
)

const CodeSandboxJobDefinitionProtected = "sandbox_job_definition_protected"

// SandboxJobDefinitionProtection applies to the definition name across
// revisions. RequireDraft is false only for an unprotected definition.
type SandboxJobDefinitionProtection struct {
	RequireDraft             bool   `json:"require_draft" jsonschema:"Set true to require all changes to be staged. Remove protection with DELETE."`
	RequirePassingGate       bool   `json:"require_passing_gate" jsonschema:"Require a passing regression gate before activating a draft."`
	ComparisonMode           string `json:"comparison_mode,omitempty" jsonschema:"Use strict (default) or matched comparison."`
	MinRuns                  *int   `json:"min_runs,omitempty" jsonschema:"Minimum comparable runs per revision (1 to 20, default 5)."`
	MaxRuntimeGrowthPercent  *int   `json:"max_runtime_growth_percent,omitempty" jsonschema:"Allowed growth in median command time (percent)."`
	MaxComputeGrowthPercent  *int   `json:"max_compute_growth_percent,omitempty" jsonschema:"Allowed growth in mean compute per job (percent)."`
	MaxSuccessRateDropPoints *int   `json:"max_success_rate_drop_points,omitempty" jsonschema:"Allowed decrease in success rate (percentage points)."`
	MaxRetryRateGrowthPoints *int   `json:"max_retry_rate_growth_points,omitempty" jsonschema:"Allowed increase in retry rate (percentage points)."`
}

func (p SandboxJobDefinitionProtection) Validate(name string) *Problem {
	if prob := ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		return prob
	}
	if !p.RequireDraft {
		return ErrValidation("set require_draft to true or delete the protection policy")
	}
	g := SandboxJobDefinitionGateRequest{
		ComparisonMode: p.ComparisonMode, MinRuns: p.MinRuns,
		MaxRuntimeGrowthPercent: p.MaxRuntimeGrowthPercent, MaxComputeGrowthPercent: p.MaxComputeGrowthPercent,
		MaxSuccessRateDropPoints: p.MaxSuccessRateDropPoints, MaxRetryRateGrowthPoints: p.MaxRetryRateGrowthPoints,
	}
	if p.RequirePassingGate {
		return g.Validate(name)
	}
	if g.hasLimits() || g.ComparisonMode != "" || g.MinRuns != nil {
		return ErrValidation("set require_passing_gate to true to configure gate settings")
	}
	return nil
}

func (c *Client) GetSandboxJobDefinitionProtection(ctx context.Context, name string) (SandboxJobDefinitionProtection, error) {
	var out SandboxJobDefinitionProtection
	if prob := ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		return out, prob
	}
	err := c.do(ctx, http.MethodGet, jobDefinitionPath(name)+"/protection", nil, &out)
	return out, err
}

func (c *Client) PutSandboxJobDefinitionProtection(ctx context.Context, name string, policy SandboxJobDefinitionProtection) (SandboxJobDefinitionProtection, error) {
	var out SandboxJobDefinitionProtection
	if prob := policy.Validate(name); prob != nil {
		return out, prob
	}
	err := c.do(ctx, http.MethodPut, jobDefinitionPath(name)+"/protection", policy, &out)
	return out, err
}

func (c *Client) DeleteSandboxJobDefinitionProtection(ctx context.Context, name string) error {
	if prob := ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		return prob
	}
	return c.do(ctx, http.MethodDelete, jobDefinitionPath(name)+"/protection", nil, nil)
}
