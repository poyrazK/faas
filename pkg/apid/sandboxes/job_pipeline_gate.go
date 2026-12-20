package sandboxes

import (
	"context"
	"math/bits"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Evaluate after the final charge settles and before the single terminal
// workflow event is written. The underlying job and its reusable outputs
// retain their actual command and quality outcomes.
func applyPipelineGate(ctx context.Context, store pipelineComparisonStore, stage agentstore.SandboxWorkflowStage, result *api.WorkflowSandboxResult) error {
	reports, err := store.SandboxPipelineComparisonReports(ctx, stage.AccountID, stage.RunID, "")
	if err != nil {
		return err
	}
	if len(reports) == 0 || reports[0].Estimate.RegressionGate == nil {
		return agentstore.ErrWorkflowStageInactive
	}
	var baseline *agentstore.SandboxPipelineReport
	if len(reports) > 1 {
		baseline = &reports[1]
	}
	gate := evaluatePipelineGate(reports[0], baseline, *reports[0].Estimate.RegressionGate, stage.StepName)
	result.RegressionGate = &gate
	if gate.Outcome == "failed" {
		result.ErrorCode = "sandbox_pipeline_regression"
	}
	return nil
}

func evaluatePipelineGate(current agentstore.SandboxPipelineReport, base *agentstore.SandboxPipelineReport, g api.SandboxPipelineRegressionGate, last string) api.SandboxPipelineGateResult {
	out := api.SandboxPipelineGateResult{Mode: g.Mode, Outcome: "not_evaluated"}
	if base == nil {
		out.Reason = "no_baseline"
		return out
	}
	out.BaselineRunID = base.RunID
	if current.Signature == "" || current.Signature != base.Signature {
		out.Reason = "configuration_changed"
		return out
	}
	if base.Status != state.WorkflowRunStatusSucceeded || !gateWorkloadComplete(*base, "") || !gateWorkloadComplete(current, last) {
		out.Reason = "incomparable_work"
		return out
	}

	now, prior := summarizePipeline(current).run, summarizePipeline(*base).run
	check := func(name string, limit *int, observed, previous *int64) {
		if limit == nil {
			return
		}
		row := api.SandboxPipelineGateCheck{Metric: name, MaxGrowthPercent: *limit, Current: observed, Baseline: previous, Outcome: "not_evaluated"}
		switch {
		case observed == nil || previous == nil:
			row.Reason = "missing_measurement"
		case *previous <= 0:
			row.Reason = "zero_baseline"
		case exceedsPercent(*observed-*previous, *previous, *limit):
			row.Outcome = "exceeded"
			out.Outcome = "warning"
			if g.Mode == "fail" {
				out.Outcome = "failed"
			}
		default:
			row.Outcome = "passed"
			if out.Outcome == "not_evaluated" {
				out.Outcome = "passed"
			}
		}
		out.Checks = append(out.Checks, row)
	}
	usageTime := func(u api.SandboxPipelineUsage) *int64 {
		if u.MissingTimelines != 0 || u.CommandMS <= 0 {
			return nil
		}
		return &u.CommandMS
	}
	check("command_ms", g.MaxDurationGrowthPercent, usageTime(now.Usage), usageTime(prior.Usage))
	check("peak_mb", g.MaxMemoryGrowthPercent, now.PeakMB, prior.PeakMB)
	check("artifact_bytes", g.MaxArtifactGrowthPercent, &now.Usage.ArtifactBytes, &prior.Usage.ArtifactBytes)
	if out.Outcome == "not_evaluated" {
		out.Reason = "no_comparable_measurements"
	}
	return out
}

// The last step is still parked while apid prepares its receipt. All prior
// stages must have succeeded with one local execution and no retries.
func gateWorkloadComplete(r agentstore.SandboxPipelineReport, last string) bool {
	if len(r.Estimate.Stages) == 0 || len(r.Attempts) != len(r.Estimate.Stages) || len(r.Retries) > 0 {
		return false
	}
	for _, receipt := range r.Receipts {
		if receipt.Mode != api.SandboxPipelineExecuted {
			return false
		}
	}
	seen := make(map[string]bool, len(r.Attempts))
	for _, a := range r.Attempts {
		if seen[a.Name] || a.Usage == nil || a.Usage.Pending != 0 || a.Usage.Retries != 0 {
			return false
		}
		seen[a.Name] = true
	}
	for _, s := range r.Estimate.Stages {
		if s.Decision.Skip || !seen[s.Name] || (s.Name != last && r.Statuses[s.Name] != state.WorkflowStepStatusSucceeded) {
			return false
		}
	}
	return true
}

// Compare the exact products without rounding the percentage or overflowing
// int64. Equality at the configured threshold is allowed.
func exceedsPercent(change, denominator int64, limit int) bool {
	if change <= 0 {
		return false
	}
	hi, lo := bits.Mul64(uint64(change), 100)
	maxHi, maxLo := bits.Mul64(uint64(denominator), uint64(limit))
	return hi > maxHi || hi == maxHi && lo > maxLo
}
