package api

import (
	"context"
	"net/http"
)

const CodeSandboxJobPromotionBlocked = "sandbox_job_promotion_blocked"

// SandboxJobDefinitionPromotion activates a newer draft without renumbering
// it. A gate always compares this draft to the expected active revision.
type SandboxJobDefinitionPromotion struct {
	Revision                 int    `json:"revision" jsonschema:"Draft revision to activate."`
	ExpectedActiveRevision   int    `json:"expected_active_revision" jsonschema:"Active revision reviewed before promotion."`
	RequirePassingGate       bool   `json:"require_passing_gate" jsonschema:"Require a passing regression gate. Omitted limits inherit the saved protection policy. Manual promotion requires false and a policy that permits it."`
	ComparisonMode           string `json:"comparison_mode,omitempty" jsonschema:"For gated promotion use strict (default) for equal workload windows or matched to pair every non-cancelled draft job with a distinct comparable active job."`
	MinRuns                  *int   `json:"min_runs,omitempty" jsonschema:"Minimum non-cancelled jobs per revision (1 to 20, default 5)."`
	MaxRuntimeGrowthPercent  *int   `json:"max_runtime_growth_percent,omitempty" jsonschema:"Allowed growth in median command time (percent)."`
	MaxComputeGrowthPercent  *int   `json:"max_compute_growth_percent,omitempty" jsonschema:"Allowed growth in mean compute per job (percent)."`
	MaxSuccessRateDropPoints *int   `json:"max_success_rate_drop_points,omitempty" jsonschema:"Allowed decrease in success rate (percentage points)."`
	MaxRetryRateGrowthPoints *int   `json:"max_retry_rate_growth_points,omitempty" jsonschema:"Allowed increase in retry rate (percentage points)."`
}

func (p SandboxJobDefinitionPromotion) GateRequest() SandboxJobDefinitionGateRequest {
	return SandboxJobDefinitionGateRequest{
		Revision: p.Revision, Baseline: p.ExpectedActiveRevision, Mode: "fail", ComparisonMode: p.ComparisonMode, MinRuns: p.MinRuns,
		MaxRuntimeGrowthPercent: p.MaxRuntimeGrowthPercent, MaxComputeGrowthPercent: p.MaxComputeGrowthPercent,
		MaxSuccessRateDropPoints: p.MaxSuccessRateDropPoints, MaxRetryRateGrowthPoints: p.MaxRetryRateGrowthPoints,
	}
}

func (p SandboxJobDefinitionPromotion) Validate(name string) *Problem {
	if prob := ValidateSandboxJobDefinitionRef(name, p.Revision); prob != nil {
		return prob
	}
	if p.ExpectedActiveRevision < 1 || p.Revision <= p.ExpectedActiveRevision {
		return ErrValidation("provide a positive expected_active_revision and a newer draft revision")
	}
	if p.RequirePassingGate {
		// Protected definitions can supply all thresholds on the server.
		return p.GateRequest().validate(name, false)
	}
	if p.ComparisonMode != "" || p.MinRuns != nil || p.GateRequest().hasLimits() {
		return ErrValidation("set require_passing_gate=true to use comparison_mode, limits or min_runs")
	}
	return nil
}

// PutSandboxJobDefinitionDraft stages a plan for an existing definition.
func (c *Client) PutSandboxJobDefinitionDraft(ctx context.Context, name string, spec CreateSandboxJobRequest) (SandboxJobDefinition, error) {
	return c.putSandboxJobDefinition(ctx, name, spec, "/draft")
}

func (c *Client) PromoteSandboxJobDefinition(ctx context.Context, name string, req SandboxJobDefinitionPromotion) (SandboxJobDefinition, error) {
	var out SandboxJobDefinition
	if prob := req.Validate(name); prob != nil {
		return out, prob
	}
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, jobDefinitionPath(name)+"/promote", req, &out)
	return out, err
}

// SandboxJobDefinitionPromotionPreview describes the first blocking check,
// if any. A ready preview never reserves the revision or authorizes a later
// promotion. GateReport contains the actual limits and evidence evaluated.
type SandboxJobDefinitionPromotionPreview struct {
	Name                   string                          `json:"name"`
	Revision               int                             `json:"revision"`
	ExpectedActiveRevision int                             `json:"expected_active_revision"`
	ActiveRevision         int                             `json:"active_revision,omitempty"`
	Ready                  bool                            `json:"ready"`
	Protected              bool                            `json:"protected"`
	Preflight              string                          `json:"preflight"`
	PreflightCode          string                          `json:"preflight_code,omitempty"`
	Gate                   string                          `json:"gate"`
	RequiredRuns           int                             `json:"required_runs"`
	ComparablePairs        int                             `json:"comparable_pairs"`
	Blockers               []string                        `json:"blockers"`
	Recommendations        []string                        `json:"recommendations"`
	GateReport             *SandboxJobDefinitionGateResult `json:"gate_report,omitempty"`
}

// PreviewSandboxJobDefinitionPromotion evaluates a promotion without activating
// the draft. Check Ready even when the request succeeds.
func (c *Client) PreviewSandboxJobDefinitionPromotion(ctx context.Context, name string, req SandboxJobDefinitionPromotion) (SandboxJobDefinitionPromotionPreview, error) {
	var out SandboxJobDefinitionPromotionPreview
	if prob := req.Validate(name); prob != nil {
		return out, prob
	}
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, jobDefinitionPath(name)+"/preview-promotion", req, &out)
	return out, err
}
