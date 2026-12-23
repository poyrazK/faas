package sandboxes

import (
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Shared by command dispatch, retry scheduling and historical replay.
func remainingJobBudget(p *agentstore.SandboxJobProgress, limit int, now time.Time) time.Duration {
	budget := time.Duration(min(p.TimeoutSeconds, limit)) * time.Second
	for _, step := range p.Steps {
		if step.StartedAt != nil {
			return budget - max(0, now.Sub(*step.StartedAt))
		}
	}
	return budget
}

// The observed dispatch limit already includes prior commands, retry waits
// and plan caps. Only lifting a binding step cap needs the original deadline.
func proposedAttemptTimeout(p *agentstore.SandboxJobProgress, a api.SandboxJobStepAttempt, policy api.SandboxJobStep, proposed int) (int, bool) {
	if proposed > 0 && proposed*1000 <= a.TimeoutMS {
		return proposed * 1000, true
	}
	if policy.TimeoutSeconds == 0 || a.TimeoutMS < policy.TimeoutSeconds*1000 {
		return a.TimeoutMS, true
	}
	if p.TimeoutSeconds <= 0 {
		return 0, false
	}
	for _, step := range p.Steps {
		if step.State == api.SandboxJobStepSkipped {
			continue
		}
		if step.StartedAt == nil || step.StartedAt.After(a.StartedAt) {
			return 0, false
		}
		break
	}
	budget := int(remainingJobBudget(p, p.TimeoutSeconds, a.StartedAt).Milliseconds())
	if a.Attempt > 1 {
		budget -= policy.RetryReserveSeconds * 1000
	}
	if budget < a.TimeoutMS {
		return 0, false
	}
	if proposed > 0 {
		budget = min(budget, proposed*1000)
	}
	return budget, true
}

// Stop at the first possible difference. Later retries might never have
// started. Worker elapsed time is an upper bound on guest command runtime.
func simulateStepTimeout(run *agentstore.SandboxJobReliabilityRun, policy api.SandboxJobStep, seconds int) api.SandboxJobTimeoutSimulationJob {
	job := api.SandboxJobTimeoutSimulationJob{JobID: run.ID, JobPath: "/v1/sandbox-jobs/" + url.PathEscape(run.ID), Outcome: "inconclusive"}
	step := recordedStep(run, policy.Name)
	if step == nil || step.State == api.SandboxJobStepSkipped {
		job.Outcome = "not_run"
		return job
	}
	job.StepState = step.State
	if problem := timeoutEvidenceProblem(step, policy.TimeoutSeconds); problem != "" {
		job.Reason = problem
		return job
	}
	for _, a := range step.AttemptHistory {
		limit, ok := proposedAttemptTimeout(&run.Progress, a, policy, seconds)
		if ok && (limit == a.TimeoutMS || a.DurationMS < int64(min(limit, a.TimeoutMS)) && a.Signal == 0) {
			continue
		}
		job.Attempt, job.DurationMS, job.RecordedTimeoutMS, job.ProposedTimeoutMS = a.Attempt, a.DurationMS, a.TimeoutMS, limit
		switch {
		case !ok:
			job.Reason = "missing_time_budget"
		case a.Signal != 0:
			job.Reason = "signalled_attempt"
		case limit > a.TimeoutMS:
			job.Reason = "extended_timeout"
		default:
			job.Outcome = "at_risk"
			job.Reason = "reduced_timeout"
			job.RecoveryAtRisk = step.State == api.SandboxJobSucceeded && step.Attempts > 1
		}
		return job
	}
	job.Outcome = "unchanged"
	return job
}
