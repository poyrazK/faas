package sandboxes

import (
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// A zero cap inherits the enclosing limit.
func stepTimeoutLimit(limit, capSeconds int) int {
	if capSeconds > 0 {
		return min(limit, capSeconds)
	}
	return limit
}

func timeoutEvidenceProblem(step *api.SandboxJobStepResult, configuredSeconds int) string {
	if problem := attemptEvidenceProblem(step); problem != "" {
		return problem
	}
	for _, a := range step.AttemptHistory {
		if a.TimeoutMS <= 0 || configuredSeconds > 0 && a.TimeoutMS > configuredSeconds*1000 {
			return "invalid_dispatch_budget"
		}
	}
	return ""
}

// Measure attempts separately so retry delays and earlier attempts never
// inflate a proposed per-attempt cap. A job gets one vote for sample size.
func stepTimeoutStats(policy api.SandboxJobStep, runs []agentstore.SandboxJobReliabilityRun, headroom, jobLimit int) api.SandboxJobStepTimeoutStats {
	stats := api.SandboxJobStepTimeoutStats{ConfiguredSeconds: policy.TimeoutSeconds, HeadroomPercent: headroom, Confidence: "insufficient"}
	var durations []int64
	var peak float64
	var signalled bool
	limit := stepTimeoutLimit(jobLimit, policy.TimeoutSeconds)
	for i := range runs {
		run := &runs[i]
		if run.State == api.SandboxJobCancelled {
			continue
		}
		step := recordedStep(run, policy.Name)
		if step == nil || step.State == api.SandboxJobStepSkipped {
			continue
		}
		if timeoutEvidenceProblem(step, policy.TimeoutSeconds) != "" {
			stats.UnmeasuredJobs++
			continue
		}
		stats.MeasuredJobs++
		if step.State == api.SandboxJobSucceeded {
			stats.SuccessfulJobs++
		}
		limit = stepTimeoutLimit(limit, run.Progress.TimeoutSeconds)
		for _, a := range step.AttemptHistory {
			durations = append(durations, a.DurationMS)
			signalled = signalled || a.Signal != 0
			usage := float64(a.DurationMS) / float64(a.TimeoutMS)
			peak = max(peak, usage)
			if usage >= 0.90 {
				stats.NearLimitAttempts++
			}
		}
	}
	n := len(durations)
	stats.Attempts = n
	if n > 0 {
		slices.Sort(durations)
		lo, hi := durations[(n-1)/2], durations[n/2]
		median, p95, maximum := lo+(hi-lo)/2, durations[(95*n-1)/100], durations[n-1]
		near := float64(stats.NearLimitAttempts) / float64(n)
		stats.MedianMS, stats.P95MS, stats.MaxMS = &median, &p95, &maximum
		stats.NearLimitRate, stats.PeakUtilization = &near, &peak
	}
	switch {
	case stats.UnmeasuredJobs > 0:
		stats.Reason = "incomplete_history"
	case signalled:
		stats.Reason = "signalled_attempt"
	case stats.SuccessfulJobs < api.SandboxJobRecommendationMinRuns:
		stats.Reason = "too_few_successes"
	default:
		stats.Confidence = "sufficient"
		// Round up, and keep a strict margin at exact-second boundaries
		// even when the caller requests zero additional headroom.
		observed := *stats.MaxMS
		seconds := max(api.SandboxJobRecommendationTimeoutFloorSec, policy.RetryMinRuntimeSeconds,
			int((observed*int64(100+headroom)+99999)/100000), int(observed/1000)+1)
		if seconds < limit {
			stats.RecommendedTimeoutSeconds = &seconds
		} else {
			stats.Reason = "no_reduction"
		}
	}
	return stats
}
