package api

import (
	"context"
	"fmt"
	"net/http"
)

const (
	SandboxJobComparisonStrict  = "strict"
	SandboxJobComparisonMatched = "matched"
)

// Omitted limits disable individual checks. An explicit zero permits no regression.
type SandboxJobDefinitionGateRequest struct {
	Revision                 int    `json:"revision,omitempty" jsonschema:"Target revision. Omit for the active plan."`
	Baseline                 int    `json:"baseline,omitempty" jsonschema:"Different baseline revision. Omit for the preceding active plan."`
	Mode                     string `json:"mode,omitempty" jsonschema:"Report breaches as fail (default) or warn. Neither mode changes jobs."`
	ComparisonMode           string `json:"comparison_mode,omitempty" jsonschema:"Use strict (default) for equal workload windows or matched to pair every non-cancelled target job with the newest unused comparable baseline job."`
	MinRuns                  *int   `json:"min_runs,omitempty" jsonschema:"Minimum non-cancelled jobs per revision (1 to 20, default 5)."`
	MaxRuntimeGrowthPercent  *int   `json:"max_runtime_growth_percent,omitempty" jsonschema:"Allowed growth in median command time (0 to 10000 percent)."`
	MaxComputeGrowthPercent  *int   `json:"max_compute_growth_percent,omitempty" jsonschema:"Allowed growth in mean compute per job (0 to 10000 percent)."`
	MaxSuccessRateDropPoints *int   `json:"max_success_rate_drop_points,omitempty" jsonschema:"Allowed decrease in success rate (0 to 100 percentage points)."`
	MaxRetryRateGrowthPoints *int   `json:"max_retry_rate_growth_points,omitempty" jsonschema:"Allowed increase in retry rate (0 to 100 percentage points)."`
}

func (r SandboxJobDefinitionGateRequest) hasLimits() bool {
	return r.MaxRuntimeGrowthPercent != nil || r.MaxComputeGrowthPercent != nil || r.MaxSuccessRateDropPoints != nil || r.MaxRetryRateGrowthPoints != nil
}

func (r SandboxJobDefinitionGateRequest) Validate(name string) *Problem {
	return r.validate(name, true)
}

func (r SandboxJobDefinitionGateRequest) validate(name string, requireLimits bool) *Problem {
	if prob := ValidateSandboxJobDefinitionRef(name, r.Revision); prob != nil {
		return prob
	}
	if prob := ValidateSandboxJobDefinitionRef(name, r.Baseline); prob != nil {
		return prob
	}
	if r.Revision != 0 && r.Revision == r.Baseline {
		return ErrValidation("revision and baseline must be different")
	}
	if r.Mode != "" && r.Mode != "fail" && r.Mode != "warn" {
		return ErrValidation("mode must be fail or warn")
	}
	if r.ComparisonMode != "" && r.ComparisonMode != SandboxJobComparisonStrict && r.ComparisonMode != SandboxJobComparisonMatched {
		return ErrValidation("comparison_mode must be strict or matched")
	}
	if r.MinRuns != nil && (*r.MinRuns < 1 || *r.MinRuns > SandboxJobHistoryWindow) {
		return ErrValidation(fmt.Sprintf("min_runs must be between 1 and %d", SandboxJobHistoryWindow))
	}
	if requireLimits && !r.hasLimits() {
		return ErrValidation("provide at least one regression limit")
	}
	for _, limit := range []*int{r.MaxRuntimeGrowthPercent, r.MaxComputeGrowthPercent} {
		if limit != nil && (*limit < 0 || *limit > SandboxPipelineGrowthPercentMax) {
			return ErrValidation(fmt.Sprintf("growth limits must be between 0 and %d percent", SandboxPipelineGrowthPercentMax))
		}
	}
	for _, limit := range []*int{r.MaxSuccessRateDropPoints, r.MaxRetryRateGrowthPoints} {
		if limit != nil && (*limit < 0 || *limit > 100) {
			return ErrValidation("rate limits must be between 0 and 100 percentage points")
		}
	}
	return nil
}

type SandboxJobDefinitionGateResult struct {
	ComparisonMode    string                          `json:"comparison_mode"`
	Matching          *SandboxJobGateMatching         `json:"matching,omitempty"`
	Current           SandboxJobRevisionSummary       `json:"current"`
	Baseline          *SandboxJobRevisionSummary      `json:"baseline,omitempty"`
	Mode              string                          `json:"mode"`
	MinRuns           int                             `json:"min_runs"`
	Window            int                             `json:"window"`
	ComparablePairs   int                             `json:"comparable_pairs"`
	Outcome           string                          `json:"outcome"`
	Reason            string                          `json:"reason,omitempty"`
	Checks            []SandboxJobDefinitionGateCheck `json:"checks"`
	SuggestedRollback *SandboxJobDefinitionRollback   `json:"suggested_rollback,omitempty"`
}

// SandboxJobGateMatching accounts for both history windows using only job IDs.
// Every non-cancelled target job must appear in a pair for a valid verdict.
type SandboxJobGateMatching struct {
	Pairs             []SandboxJobGatePair `json:"pairs"`
	UnmatchedCurrent  []string             `json:"unmatched_current,omitempty"`
	ExcludedBaseline  []string             `json:"excluded_baseline,omitempty"`
	CancelledCurrent  []string             `json:"cancelled_current,omitempty"`
	CancelledBaseline []string             `json:"cancelled_baseline,omitempty"`
}

type SandboxJobGatePair struct {
	CurrentJobID  string `json:"current_job_id"`
	BaselineJobID string `json:"baseline_job_id"`
}

// Observed is positive for deterioration, including a drop in success rate.
type SandboxJobDefinitionGateCheck struct {
	Metric   string   `json:"metric"`
	Unit     string   `json:"unit"`
	Limit    int      `json:"limit"`
	Observed *float64 `json:"observed,omitempty"`
	Outcome  string   `json:"outcome"`
	Reason   string   `json:"reason"`
}

func (c *Client) EvaluateSandboxJobDefinitionGate(ctx context.Context, name string, req SandboxJobDefinitionGateRequest) (SandboxJobDefinitionGateResult, error) {
	var out SandboxJobDefinitionGateResult
	if prob := req.Validate(name); prob != nil {
		return out, prob
	}
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, jobDefinitionPath(name)+"/evaluate-gate", req, &out)
	return out, err
}
