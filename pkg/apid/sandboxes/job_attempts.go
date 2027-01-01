package sandboxes

import (
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// An older checkpoint may already have attempts without individual receipts.
// Never infer their log boundaries or attach their results to a later attempt.
func latestJobAttempt(step *api.SandboxJobStepResult) *api.SandboxJobStepAttempt {
	n := len(step.AttemptHistory)
	if n == 0 || step.AttemptHistory[n-1].Attempt != step.Attempts {
		return nil
	}
	return &step.AttemptHistory[n-1]
}

func finishJobAttempt(step *api.SandboxJobStepResult, p *agentstore.SandboxJobProgress, state string, finished time.Time) {
	a := latestJobAttempt(step)
	if a == nil || a.FinishedAt != nil {
		return
	}
	if finished.Before(a.StartedAt) {
		finished = a.StartedAt
	}
	a.State, a.FinishedAt = state, &finished
	a.DurationMS = finished.Sub(a.StartedAt).Milliseconds()
	a.Signal, a.TimedOut = p.Signal, p.TimedOut
	if p.ExitCodeObserved {
		a.ExitCode = p.ExitCode
	}
	switch {
	case state == api.SandboxJobCancelled:
		a.RetryReason = "cancelled"
	case p.Signal != 0:
		a.RetryReason = "signal"
	case p.ExitCode == nil:
		a.RetryReason = "interrupted"
	case !p.ExitCodeObserved:
		a.RetryReason = "unconfirmed_exit"
	}
}

func scheduleJobRetry(p *agentstore.SandboxJobProgress, step *api.SandboxJobStepResult, policy api.SandboxJobStep) bool {
	if !p.ExitCodeObserved || p.ExitCode == nil || *p.ExitCode == 0 || p.Signal != 0 || step.Attempts < 1 || step.FinishedAt == nil {
		return false
	}
	reason, retryAt := jobRetryDecision(policy, p, step.Attempts, *step.FinishedAt)
	if a := latestJobAttempt(step); a != nil {
		a.RetryReason, a.RetryAt = reason, retryAt
	} else if policy.RetryBackoffSeconds > 0 || hasRetryBudget(policy) {
		// A legacy checkpoint cannot record the delay or a skipped dispatch.
		return false
	}
	return retryAt != nil
}

func jobRetryDecision(policy api.SandboxJobStep, p *agentstore.SandboxJobProgress, attempt int, finished time.Time) (string, *time.Time) {
	switch {
	case policy.Retries == 0:
		return "retries_disabled", nil
	case len(policy.RetryOnExitCodes) > 0 && !slices.Contains(policy.RetryOnExitCodes, *p.ExitCode):
		return "exit_code_not_selected", nil
	case attempt > policy.Retries:
		return "retries_exhausted", nil
	}
	delay := time.Duration(policy.RetryBackoffSeconds) * time.Second
	if policy.RetryBackoff == api.SandboxJobRetryExponential {
		delay <<= attempt - 1
	}
	if delay > 0 || hasRetryBudget(policy) {
		available := remainingJobBudget(p, p.TimeoutSeconds, finished) - delay
		if _, reason := retryRuntime(policy, available); reason != "" {
			return reason, nil
		}
	}
	at := finished.Add(delay)
	if len(policy.RetryOnExitCodes) > 0 {
		return "exit_code_matched", &at
	}
	return "nonzero_exit", &at
}

// next_at avoids polling a delayed job. The checkpoint also fences an early
// claim, including after a restart or a worker clock adjustment.
func pendingJobRetry(job *agentstore.SandboxJob, now time.Time) time.Duration {
	if job.State != api.SandboxJobReady {
		return 0
	}
	step := currentJobStep(job)
	if step == nil || step.State != api.SandboxJobStepPending {
		return 0
	}
	if a := latestJobAttempt(step); a != nil && a.RetryAt != nil {
		return max(0, a.RetryAt.Sub(now))
	}
	return 0
}
