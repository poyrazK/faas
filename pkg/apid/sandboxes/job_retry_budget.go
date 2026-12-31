package sandboxes

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func hasRetryBudget(policy api.SandboxJobStep) bool {
	return policy.RetryMinRuntimeSeconds > 0 || policy.RetryReserveSeconds > 0
}

func retryBudgetReason(reason string) bool {
	return reason == "retry_min_runtime" || reason == "retry_reserve" || reason == "insufficient_time"
}

// Apply the reserve once to the shared budget before the per-attempt cap.
// A minimum is an eligibility condition, never an extension of a timeout.
func retryRuntime(policy api.SandboxJobStep, remaining time.Duration) (time.Duration, string) {
	if remaining < time.Millisecond {
		return 0, "insufficient_time"
	}
	remaining -= time.Duration(policy.RetryReserveSeconds) * time.Second
	if remaining < time.Millisecond {
		return 0, "retry_reserve"
	}
	if policy.TimeoutSeconds > 0 {
		remaining = min(remaining, time.Duration(policy.TimeoutSeconds)*time.Second)
	}
	if remaining < time.Duration(policy.RetryMinRuntimeSeconds)*time.Second {
		return 0, "retry_min_runtime"
	}
	return remaining, ""
}

type retryBudgetGuard struct {
	previous api.SandboxJobStepResult
	policy   api.SandboxJobStep
	limit    int
}

func pendingRetryBudget(job *agentstore.SandboxJob, limit int) *retryBudgetGuard {
	step := currentJobStep(job)
	i := len(job.Progress.Steps) - 1
	if step == nil || step.State != api.SandboxJobStepPending || i >= len(job.Request.Steps) {
		return nil
	}
	policy := job.Request.Steps[i]
	if !hasRetryBudget(policy) {
		return nil
	}
	return &retryBudgetGuard{previous: *step, policy: policy, limit: limit}
}

// The retry is only prepared at this point. Restore the completed attempt
// if the worker arrived late, without counting an unissued command or
// losing the original failure when diagnostics and cleanup follow.
func (h *Handler) checkRetryDispatch(ctx context.Context, job *agentstore.SandboxJob, token string, guard *retryBudgetGuard) int {
	now := h.now().UTC()
	p := &job.Progress
	step := &p.Steps[len(p.Steps)-1]
	allowed, reason := retryRuntime(guard.policy, remainingJobBudget(p, guard.limit, now))
	if reason == "" {
		a := latestJobAttempt(step)
		a.TimeoutMS = min(a.TimeoutMS, int(allowed.Milliseconds()))
		a.StartedAt = now
		step.TimeoutSeconds = (a.TimeoutMS + 999) / 1000
		if p.AttemptStartedAt != nil {
			p.AttemptStartedAt = &now
		}
		return a.TimeoutMS
	}
	*step = guard.previous
	recordSkippedRetry(p, reason, now)
	if reason == "insufficient_time" {
		h.expireJobCommands(job, now)
	} else {
		h.afterJobCommand(ctx, job, token, now, advancePastJobStep(job))
	}
	return 0
}

func recordSkippedRetry(p *agentstore.SandboxJobProgress, reason string, now time.Time) {
	step := &p.Steps[len(p.Steps)-1]
	p.AttemptStartedAt = nil
	p.ExitCode, p.ExitCodeObserved, p.Signal, p.TimedOut = step.ExitCode, step.ExitCode != nil, step.Signal, step.TimedOut
	step.State = api.SandboxJobFailed
	step.FinishedAt = &now
	if a := latestJobAttempt(step); a != nil {
		a.RetryReason, a.RetrySkippedAt = reason, &now
		step.FinishedAt = a.FinishedAt
	}
}
