package sandboxes

import (
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// A two-attempt recovery with ten seconds of backoff between attempts.
func timeoutRecovery(id string, firstMS, secondMS int64) agentstore.SandboxJobReliabilityRun {
	start := time.Unix(1800000000, 0).UTC()
	first := start.Add(time.Duration(firstMS) * time.Millisecond)
	retry := first.Add(10 * time.Second)
	end := retry.Add(time.Duration(secondMS) * time.Millisecond)
	failure, success := 75, 0
	step := api.SandboxJobStepResult{Name: "test", State: api.SandboxJobSucceeded, Attempts: 2, StartedAt: &start, FinishedAt: &end,
		DurationMS: end.Sub(start).Milliseconds(), ExitCode: &success, AttemptHistory: []api.SandboxJobStepAttempt{
			{Attempt: 1, State: api.SandboxJobFailed, ExitCode: &failure, StartedAt: start, FinishedAt: &first, RetryAt: &retry, DurationMS: firstMS, TimeoutMS: 20000},
			{Attempt: 2, State: api.SandboxJobSucceeded, ExitCode: &success, StartedAt: retry, FinishedAt: &end, DurationMS: secondMS, TimeoutMS: 20000},
		}}
	return agentstore.SandboxJobReliabilityRun{ID: id, State: api.SandboxJobSucceeded,
		Progress: agentstore.SandboxJobProgress{TimeoutSeconds: 45, Steps: []api.SandboxJobStepResult{step}}}
}

func TestSandboxJobTimeoutAdvicePreservesObservedRecoveries(t *testing.T) {
	policy := api.SandboxJobStep{Name: "test", TimeoutSeconds: 20}
	var runs []agentstore.SandboxJobReliabilityRun
	for i := range 10 {
		runs = append(runs, timeoutRecovery(fmt.Sprint(i), int64(1000+i*1000), int64(3000+i*1000)))
	}
	for _, tc := range []struct{ headroom, expected int }{{0, 13}, {25, 15}, {50, 18}, {100, 0}} {
		got := stepTimeoutStats(policy, runs, tc.headroom, 45)
		if got.Confidence != "sufficient" || got.SuccessfulJobs != 10 || got.Attempts != 20 || got.MedianMS == nil || *got.MedianMS != 6500 ||
			got.P95MS == nil || *got.P95MS != 11000 || got.MaxMS == nil || *got.MaxMS != 12000 || got.PeakUtilization == nil || *got.PeakUtilization != 0.6 {
			t.Fatalf("unexpected attempt population %+v", got)
		}
		if tc.expected == 0 {
			if got.RecommendedTimeoutSeconds != nil || got.Reason != "no_reduction" {
				t.Fatalf("unexpected increase %+v", got)
			}
			continue
		}
		if got.RecommendedTimeoutSeconds == nil || *got.RecommendedTimeoutSeconds != tc.expected {
			t.Fatalf("headroom %d gave %+v", tc.headroom, got)
		}
		for i := range runs {
			if job := simulateStepTimeout(&runs[i], policy, *got.RecommendedTimeoutSeconds); job.Outcome != "unchanged" {
				t.Fatalf("advice endangers observed recovery %+v", job)
			}
		}
	}
	if got := stepTimeoutStats(policy, runs[:4], 25, 45); got.Confidence != "insufficient" || got.RecommendedTimeoutSeconds != nil {
		t.Fatalf("counted attempts instead of jobs %+v", got)
	}
	protected := policy
	protected.RetryMinRuntimeSeconds = 18
	if got := stepTimeoutStats(protected, runs, 25, 45); got.RecommendedTimeoutSeconds == nil || *got.RecommendedTimeoutSeconds != 18 {
		t.Fatalf("recommendation conflicts with retry minimum %+v", got)
	}
	runs[0].Progress.Steps[0].AttemptHistory = nil
	if got := stepTimeoutStats(policy, runs, 25, 45); got.UnmeasuredJobs != 1 || got.RecommendedTimeoutSeconds != nil {
		t.Fatalf("missing evidence %+v", got)
	}
}

func TestSandboxJobTimeoutReplayFirstChange(t *testing.T) {
	policy := api.SandboxJobStep{Name: "test", TimeoutSeconds: 20}
	run := timeoutRecovery("recovered", 10000, 12000)
	for _, tc := range []struct{ seconds, attempt int }{{9, 1}, {10, 1}, {11, 2}, {12, 2}, {13, 0}, {20, 0}, {0, 0}} {
		got := simulateStepTimeout(&run, policy, tc.seconds)
		if got.Attempt != tc.attempt || tc.attempt == 0 && got.Outcome != "unchanged" || tc.attempt != 0 && (got.Outcome != "at_risk" || !got.RecoveryAtRisk) {
			t.Fatalf("cap %d resulted in %+v", tc.seconds, got)
		}
	}
	last := &run.Progress.Steps[0].AttemptHistory[1]
	// Removing the cap restores only the 25 seconds left after the initial
	// ten-second attempt and ten-second wait.
	if ms, ok := proposedAttemptTimeout(&run.Progress, *last, policy, 0); !ok || ms != 25000 {
		t.Fatalf("remaining %d %v", ms, ok)
	}
	reserved := policy
	reserved.RetryReserveSeconds = 4
	if ms, ok := proposedAttemptTimeout(&run.Progress, *last, reserved, 0); !ok || ms != 21000 {
		t.Fatalf("remaining after reserve %d %v", ms, ok)
	}
	run.Progress.TimeoutSeconds = 32
	last.TimeoutMS = 12000
	if got := simulateStepTimeout(&run, policy, 15); got.Outcome != "unchanged" {
		t.Fatalf("shared budget %+v", got)
	}
	if got := stepTimeoutStats(policy, []agentstore.SandboxJobReliabilityRun{run}, 25, 45); got.NearLimitAttempts != 1 || got.NearLimitRate == nil || *got.NearLimitRate != 0.5 {
		t.Fatalf("utilization %+v", got)
	}
}
