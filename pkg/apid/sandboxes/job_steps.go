package sandboxes

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// nextJobCommand prepares the step recorded by the starting checkpoint. The
// first dispatch fixes the shared budget, even across restarts or plan changes.
func (h *Handler) nextJobCommand(job *agentstore.SandboxJob, timeout int) ([]string, int, bool) {
	p := &job.Progress
	if len(job.Request.Steps) == 0 {
		p.TimeoutSeconds = timeout
		return job.Request.Command, timeout * 1000, true
	}

	now := h.now().UTC()
	skipJobSteps(job)
	index := len(p.Steps)
	retrying := index > 0 && p.Steps[index-1].State == api.SandboxJobStepPending
	if retrying {
		index--
	}
	if index >= len(job.Request.Steps) {
		h.finishJob(job, api.SandboxJobFailed, api.ErrCapacity("the sandbox job has inconsistent step progress"))
		return nil, 0, false
	}
	if p.TimeoutSeconds == 0 {
		p.TimeoutSeconds = timeout
	}
	remaining := remainingJobBudget(p, timeout, now)
	if remaining < time.Millisecond {
		if retrying && hasRetryBudget(job.Request.Steps[index]) {
			recordSkippedRetry(p, "insufficient_time", now)
		}
		h.expireJobCommands(job, now)
		return nil, 0, false
	}

	step := job.Request.Steps[index]
	if step.TimeoutSeconds > 0 {
		remaining = min(remaining, time.Duration(step.TimeoutSeconds)*time.Second)
	}
	if !retrying {
		p.Steps = append(p.Steps, api.SandboxJobStepResult{Name: step.Name, StartedAt: &now})
	}
	result := &p.Steps[index]
	result.Attempts++
	result.State = api.SandboxJobStarting
	result.ExitCode, result.Signal, result.TimedOut = nil, 0, false
	result.TimeoutSeconds = int((remaining + time.Second - 1) / time.Second)
	result.AttemptHistory = append(result.AttemptHistory, api.SandboxJobStepAttempt{
		Attempt: result.Attempts, State: api.SandboxJobStarting, StartedAt: now, TimeoutMS: int(remaining.Milliseconds()),
		StdoutOffset: result.StdoutBytes, StderrOffset: result.StderrBytes,
	})
	return step.Command, int(remaining.Milliseconds()), true
}

func (h *Handler) expireJobCommands(job *agentstore.SandboxJob, now time.Time) {
	job.Progress.Failure = &api.SandboxJobFailure{
		Phase: api.SandboxJobPhaseCommand, Code: api.SandboxJobFailureTimeBudget,
		Message:    "The job time budget expired before the next step could start.",
		NextAction: "Review completed steps before increasing timeout_seconds or rerunning the job.",
	}
	finishJobStep(job, api.SandboxJobFailed, now)
	h.endJobCommands(job, api.SandboxJobFailed, now)
}

// Skip without spending a worker tick per disabled step. A failed command
// remains a failure even if all following diagnostics and cleanup succeed.
func skipJobSteps(job *agentstore.SandboxJob) *api.SandboxJobStepResult {
	p := &job.Progress
	var failed *api.SandboxJobStepResult
	for i := range p.Steps {
		if p.Steps[i].State == api.SandboxJobFailed {
			failed = &p.Steps[i]
			break
		}
	}
	if len(p.Steps) > 0 && p.Steps[len(p.Steps)-1].State == api.SandboxJobStepPending {
		return failed
	}
	for len(p.Steps) < len(job.Request.Steps) {
		step := job.Request.Steps[len(p.Steps)]
		run := failed == nil
		switch step.If {
		case api.SandboxJobIfFailure:
			run = failed != nil
		case api.SandboxJobIfAlways:
			run = true
		}
		if run {
			break
		}
		p.Steps = append(p.Steps, api.SandboxJobStepResult{Name: step.Name, State: api.SandboxJobStepSkipped, TimeoutSeconds: step.TimeoutSeconds})
	}
	return failed
}

// Only a confirmed, nonzero process exit is retryable. A stale starting
// checkpoint, an unknown exit, a signal or a lost VM never reaches a retry.
func advanceJobSteps(job *agentstore.SandboxJob) bool {
	p := &job.Progress
	if len(p.Steps) == 0 {
		return false
	}
	i := len(p.Steps) - 1
	step := &p.Steps[i]
	if scheduleJobRetry(p, step, job.Request.Steps[i]) {
		step.State, step.FinishedAt = api.SandboxJobStepPending, nil
		return true
	}
	return advancePastJobStep(job)
}

// A retry declined at dispatch must not go through retry scheduling again.
func advancePastJobStep(job *agentstore.SandboxJob) bool {
	p := &job.Progress
	failed := skipJobSteps(job)
	if len(p.Steps) < len(job.Request.Steps) {
		return true
	}
	if failed != nil {
		p.ExitCode, p.Signal, p.TimedOut = failed.ExitCode, failed.Signal, failed.TimedOut
		p.ExitCodeObserved = failed.ExitCode != nil && *failed.ExitCode != 0
	}
	return false
}

func currentJobStep(job *agentstore.SandboxJob) *api.SandboxJobStepResult {
	steps := job.Progress.Steps
	if len(steps) == 0 {
		return nil
	}
	last := &steps[len(steps)-1]
	if last.FinishedAt != nil || last.State == api.SandboxJobStepSkipped {
		return nil
	}
	return last
}

func finishJobStep(job *agentstore.SandboxJob, state string, now time.Time) {
	step := currentJobStep(job)
	if step == nil {
		return
	}
	finished := now.UTC()
	if step.StartedAt != nil {
		if finished.Before(*step.StartedAt) {
			finished = *step.StartedAt
		}
		step.DurationMS = finished.Sub(*step.StartedAt).Milliseconds()
	}
	step.State, step.FinishedAt = state, &finished
	finishJobAttempt(step, &job.Progress, state, finished)
	step.ExitCode, step.Signal, step.TimedOut = job.Progress.ExitCode, job.Progress.Signal, job.Progress.TimedOut
}

func jobArchivePaths(job *agentstore.SandboxJob) []string {
	if job.Request.OnFailure == api.SandboxJobSaveWorkspace && jobCommandOutcome(job) == api.SandboxJobFailed {
		return []string{"."}
	}
	if job.Request.Artifact != "" {
		return []string{job.Request.Artifact}
	}
	return job.Request.Artifacts
}

// jobStepLogs derives ranges from per-step retained lengths, never from guest
// offsets (which may include dropped output). No log data is duplicated.
func jobStepLogs(job agentstore.SandboxJob, name string, attempt int) (api.SandboxJobLogs, bool, bool) {
	logs := job.Progress.Logs
	for _, step := range job.StepResults() {
		if !validLogRange(logs.Stdout, 0, step.StdoutBytes) || !validLogRange(logs.Stderr, 0, step.StderrBytes) {
			return api.SandboxJobLogs{}, false, false
		}
		if step.Name == name {
			logs.Stdout = logs.Stdout[:step.StdoutBytes]
			logs.Stderr = logs.Stderr[:step.StderrBytes]
			logs.Truncated = step.LogsTruncated
			if attempt != 0 {
				return jobAttemptLogs(logs, step.AttemptHistory, attempt)
			}
			return logs, step.FinishedAt != nil || step.State == api.SandboxJobStepSkipped, true
		}
		logs.Stdout = logs.Stdout[step.StdoutBytes:]
		logs.Stderr = logs.Stderr[step.StderrBytes:]
	}
	return api.SandboxJobLogs{}, false, false
}

func validLogRange(data []byte, offset, size int) bool {
	return offset >= 0 && size >= 0 && offset <= len(data) && size <= len(data)-offset
}

func jobAttemptLogs(logs api.SandboxJobLogs, history []api.SandboxJobStepAttempt, number int) (api.SandboxJobLogs, bool, bool) {
	for _, a := range history {
		if a.Attempt != number {
			continue
		}
		if !validLogRange(logs.Stdout, a.StdoutOffset, a.StdoutBytes) || !validLogRange(logs.Stderr, a.StderrOffset, a.StderrBytes) {
			break
		}
		logs.Stdout = logs.Stdout[a.StdoutOffset : a.StdoutOffset+a.StdoutBytes]
		logs.Stderr = logs.Stderr[a.StderrOffset : a.StderrOffset+a.StderrBytes]
		logs.Truncated = a.LogsTruncated
		return logs, a.FinishedAt != nil, true
	}
	return api.SandboxJobLogs{}, false, false
}
