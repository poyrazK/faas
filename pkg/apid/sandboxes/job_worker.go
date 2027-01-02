package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const jobStepDelay = 2 * time.Second

// Most commands and every cleanup end within seconds. Look often at first, so
// that a short job does not spend its time waiting for the next look.
const (
	jobQuickDelay  = 500 * time.Millisecond
	jobQuickWindow = 10 * time.Second
)

const jobStepTimeout = agentstore.SandboxJobLease - 15*time.Second

// RunJobs processes bounded steps. A reclaimed job resumes its last durable
// checkpoint, with dispatch and snapshot creation fenced before either call.
func (h *Handler) RunJobs(ctx context.Context) {
	if h.Jobs == nil || h.JobClient == nil || h.JobAccount == nil || h.Store == nil {
		return
	}
	if h.JobPipelines && h.JobWorkflowEvents != nil {
		go h.runWorkflowStages(ctx)
	}
	if _, ok := h.Jobs.(pullRequestRunStore); ok && h.JobPullRequest != nil {
		go h.runPullRequestJobs(ctx, "process sandbox job pull request run", h.ProcessPullRequestRun)
		go h.runPullRequestJobs(ctx, "process sandbox job schedule", h.ProcessJobSchedule)
		if h.JobFailureMail != nil {
			go h.runJobFailureEmails(ctx)
		}
	}
	for i := range 3 {
		// Spread the idle workers, so that one of them soon sees a new job.
		go h.runJobLoop(ctx, h.Jobs.ClaimSandboxJob, false, time.Duration(i+1)*jobStepDelay/4)
	}
	// Leave a worker available for command polling and cleanup when the
	// other workers are occupied by long archive writes.
	h.runJobLoop(ctx, h.Jobs.ClaimSandboxJobWithoutArchiving, true, 0)
}

func (h *Handler) runJobLoop(ctx context.Context, claim func(context.Context) (agentstore.SandboxJob, error), prune bool, offset time.Duration) {
	timer := time.NewTimer(offset)
	defer timer.Stop()
	var nextPrune, quickUntil time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if prune && !h.now().Before(nextPrune) {
			pruneCtx, stop := context.WithTimeout(ctx, 3*time.Second)
			err := h.Jobs.PruneSandboxJobs(pruneCtx)
			stop()
			if err == nil {
				nextPrune = h.now().Add(time.Minute)
			}
		}
		next, err := h.processJob(ctx, claim)
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) && !errors.Is(err, agentstore.ErrSandboxJobLeaseLost) && ctx.Err() == nil && h.Log != nil {
			h.Log.WarnContext(ctx, "process sandbox job", "err", err)
		}
		if err == nil && next < jobStepDelay {
			quickUntil = h.now().Add(jobStepDelay)
		}
		timer.Reset(jobLoopWait(err, h.now().Before(quickUntil)))
	}
}

// jobLoopWait is how long a worker rests. After a step it claims again at
// once: the store decides when each job is due. Without a due job it asks again
// soon only while one of its jobs is quick. An error never retries fast.
func jobLoopWait(err error, quick bool) time.Duration {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, agentstore.ErrNotFound) && quick:
		return jobQuickDelay
	}
	return jobStepDelay
}

// jobMark changes whenever a step moved the job forward.
type jobMark struct {
	state                    string
	phases, cache, artifacts int
}

func markJob(job *agentstore.SandboxJob) jobMark {
	return jobMark{job.State, len(job.Progress.Timeline), len(job.Progress.Cache), len(job.Progress.Artifacts)}
}

// nextJobDelay schedules the job's next step: at once after progress, and
// otherwise when the command, the sandbox or the cleanup should be looked at.
func nextJobDelay(before jobMark, job *agentstore.SandboxJob, now time.Time) time.Duration {
	if wait := pendingJobRetry(job, now); wait > 0 {
		// Round up so that the worker releases the lease for the entire
		// remaining delay.
		return (wait + time.Second - 1) / time.Second * time.Second
	}
	if markJob(job) != before {
		return 0
	}
	timeline := job.Progress.Timeline
	if len(timeline) == 0 {
		return jobStepDelay
	}
	since := timeline[len(timeline)-1].StartedAt
	if step := currentJobStep(job); step != nil && step.StartedAt != nil && step.StartedAt.After(since) {
		since = *step.StartedAt
	}
	if now.Sub(since) < jobQuickWindow {
		return jobQuickDelay
	}
	return jobStepDelay
}

// ProcessJob runs one leased step. Keeping it separate from the poll loop also
// allows integration fixtures to simulate a worker restart between steps.
func (h *Handler) ProcessJob(ctx context.Context) error {
	_, err := h.processJob(ctx, h.Jobs.ClaimSandboxJob)
	return err
}

// processJob also returns when the job's next step is due. An ended job has
// none, which counts as the ordinary delay.
func (h *Handler) processJob(ctx context.Context, claim func(context.Context) (agentstore.SandboxJob, error)) (time.Duration, error) {
	claimCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	job, err := claim(claimCtx)
	stop()
	if err != nil {
		return jobStepDelay, err
	}
	job.Progress.Timeline = slices.Clone(job.Progress.Timeline)
	job.Progress.Steps = slices.Clone(job.Progress.Steps)
	if step := currentJobStep(&job); step != nil {
		step.AttemptHistory = slices.Clone(step.AttemptHistory)
	}
	job.Progress.Artifacts = slices.Clone(job.Progress.Artifacts)
	job.Progress.Cache = slices.Clone(job.Progress.Cache)
	before := markJob(&job)
	timeout := jobStepTimeout
	if job.State == api.SandboxJobArchiving && !job.CancelRequested {
		timeout = api.SandboxWorkspacePersistTimeout()
	}
	stepCtx, cancel := context.WithTimeout(ctx, timeout)
	err = h.stepJob(stepCtx, &job)
	cancel()
	if ctx.Err() != nil {
		return jobStepDelay, ctx.Err()
	}
	saveCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	next := jobStepDelay
	if err == nil {
		delay := nextJobDelay(before, &job, h.now())
		if !job.View().Done() {
			next = delay
		}
		err = h.Jobs.SaveSandboxJob(saveCtx, job, delay, true)
	}
	if errors.Is(err, agentstore.ErrSandboxJobLeaseLost) {
		// Release the checkpoint for teardown and discard any archive this
		// lease completed if cancellation won.
		archiveID := job.Progress.ArchiveAttemptSnapshotID
		if archiveID == "" && job.Progress.Archive != nil {
			archiveID = job.Progress.Archive.SnapshotID
		}
		return next, h.Jobs.ReleaseSandboxJob(saveCtx, job.ID, job.Lease, archiveID)
	}
	return next, err
}

func (h *Handler) stepJob(ctx context.Context, job *agentstore.SandboxJob) error {
	if job.State == api.SandboxJobQueued && len(job.Progress.Timeline) == 0 {
		started := job.CreatedAt
		if q := job.Progress.Queue; q != nil && q.EndedAt != nil {
			started = *q.EndedAt
		}
		if started.IsZero() {
			started = h.now()
		}
		startJobPhase(job, api.SandboxJobPhaseProvisioning, started)
	}
	if job.State == api.SandboxJobClosing {
		return h.closeJob(ctx, job)
	}
	if job.CancelRequested {
		h.finishJob(job, api.SandboxJobCancelled, nil)
		return nil
	}
	if pendingJobRetry(job, h.now()) > 0 {
		return nil
	}
	if job.State == api.SandboxJobSavingArchive {
		if job.Progress.CacheAttempt > 0 {
			h.recoverJobCache(ctx, job)
			return nil
		}
		return h.reconcileJobArchive(ctx, job)
	}
	if job.State == api.SandboxJobStarting {
		h.finishJob(job, api.SandboxJobFailed, api.ErrCapacity("the worker stopped while dispatching a command"))
		return nil
	}
	sb, err := h.Store.Sandbox(ctx, job.AccountID, job.SandboxID)
	if errors.Is(err, agentstore.ErrNotFound) || err == nil && (agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil) {
		if savingOnlyCache(job) {
			// Required work completed before this optional cache fill.
			h.finishJob(job, api.SandboxJobSucceeded, nil)
			return nil
		}
		problem := api.ErrCapacity("the sandbox ended before the job completed")
		if err == nil {
			job.Progress.Failure = sandboxJobSessionFailure(job, sb.OutcomeCode, sb.OutcomeMessage)
			if build := job.Request.TemplateBuild; build != nil && sb.OutcomeCode == api.CodeSandboxTemplateBuildUnavailable {
				problem = api.ErrSandboxTemplateBuildUnavailable(job.Request.Template, build.BuildID)
			}
		}
		h.finishJob(job, api.SandboxJobFailed, problem)
		return nil
	}
	if err != nil {
		return err
	}
	if sb.State != agentstore.SandboxReady && sb.State != agentstore.SandboxFrozen {
		return nil
	}
	acct, err := h.JobAccount(ctx, job.AccountID)
	if err != nil {
		return err
	}
	switch job.State {
	case api.SandboxJobQueued:
		now := h.now()
		timeline := job.Progress.Timeline
		if timeline[len(timeline)-1].Name == api.SandboxJobPhaseProvisioning {
			finishJobPhase(job, api.SandboxJobSucceeded, now)
		}
		if job.Request.SnapshotID != "" {
			// The node restores the snapshot before it marks the VM ready.
			startJobPhase(job, api.SandboxJobPhaseCommand, now)
			job.State = api.SandboxJobReady
			return nil
		}
		startJobPhase(job, api.SandboxJobPhasePreparingSource, now)
		return h.checkoutJob(ctx, job, acct)
	case api.SandboxJobReady:
		if len(job.Request.Cache) > 0 && h.restoreJobCache(ctx, job, h.view(acct, sb, true).Token) {
			return nil
		}
		if len(job.Request.PreviousOutputs) > 0 && !job.Progress.InputsPrepared {
			data, err := json.Marshal(job.Request.PreviousOutputs)
			if err == nil {
				_, err = h.JobClient.WriteSandboxFile(ctx, job.SandboxID, h.view(acct, sb, true).Token, path.Join(sandboxJobWorkdir(job), ".gregale-inputs.json"), data, false)
			}
			if err != nil {
				h.finishJob(job, api.SandboxJobFailed, api.ErrCapacity("could not prepare sandbox workflow inputs"))
				return nil //nolint:nilerr // The job is finished as failed; the worker itself succeeded.
			}
			job.Progress.InputsPrepared = true
		}
		return h.startJobCommand(ctx, job, acct, sb)
	case api.SandboxJobRunning:
		return h.pollJobCommand(ctx, job, h.view(acct, sb, true).Token)
	case api.SandboxJobArchiving:
		if savingOnlyCache(job) {
			return h.saveJobCache(ctx, job, h.view(acct, sb, true).Token, nextCacheSave(job))
		}
		return h.saveJobArchive(ctx, job, h.view(acct, sb, true).Token)
	}
	return fmt.Errorf("unexpected sandbox job state %q", job.State)
}

func (h *Handler) checkoutJob(ctx context.Context, job *agentstore.SandboxJob, acct state.Account) error {
	// Keep source preparation visible while the checkout request is in flight.
	if err := h.Jobs.SaveSandboxJob(ctx, *job, 0, false); err != nil {
		return err
	}
	narrow, cancel := context.WithTimeout(ctx, api.SandboxCheckoutTimeout)
	defer cancel()
	checkout, prob := h.checkout(narrow, acct, job.SandboxID, job.Request.SandboxCheckoutRequest, false, "")
	if prob == nil && job.Request.WorkflowStage != nil && checkout.CommitSHA != job.Request.Ref {
		prob = api.ErrValidation("workflow checkout does not match the pinned commit")
	}
	if prob != nil {
		h.finishJob(job, api.SandboxJobFailed, prob)
		return nil
	}
	job.Progress.Checkout = &checkout
	now := h.now()
	finishJobPhase(job, api.SandboxJobSucceeded, now)
	startJobPhase(job, api.SandboxJobPhaseCommand, now)
	job.State = api.SandboxJobReady
	return nil
}

func (h *Handler) startJobCommand(ctx context.Context, job *agentstore.SandboxJob, acct state.Account, sb agentstore.Sandbox) error {
	startJobPhase(job, api.SandboxJobPhaseCommand, h.now())
	token := h.view(acct, sb, true).Token
	if token == "" {
		h.finishJob(job, api.SandboxJobFailed, api.ErrCapacity("the sandbox could not authorize the command"))
		return nil
	}
	timeout := api.SandboxExecTimeoutMaxSec[acct.Plan.PlanIndex()]
	if requested := job.Request.TimeoutSeconds; requested > 0 {
		if job.Request.RerunOf != "" && requested > timeout {
			h.finishJob(job, api.SandboxJobFailed, api.ErrAgentLimit(acct.Plan, "SandboxExecTimeoutMaxSec", timeout, requested))
			return nil
		}
		timeout = min(timeout, requested)
	}
	if timeout == 0 {
		h.finishJob(job, api.SandboxJobFailed, api.ErrSandboxUnsupported("exec", "sandbox commands are unavailable on this plan"))
		return nil
	}
	env, secrets, prob := h.JobSecrets.commandEnv(ctx, job.AccountID, job.Request)
	if prob != nil {
		h.finishJob(job, api.SandboxJobFailed, prob)
		return nil
	}
	env = jobCommandEnv(job, env)
	guard := pendingRetryBudget(job, timeout)
	command, timeoutMS, ok := h.nextJobCommand(job, timeout)
	if !ok {
		return nil
	}
	if guard != nil {
		timeoutMS = h.checkRetryDispatch(ctx, job, token, guard)
		if timeoutMS == 0 {
			return nil
		}
	}
	job.Progress.Secrets = secrets
	if job.Request.Definition != nil {
		started := h.now().UTC()
		job.Progress.AttemptStartedAt = &started
	}
	job.State = api.SandboxJobStarting
	if err := h.Jobs.SaveSandboxJob(ctx, *job, 0, false); err != nil {
		return err
	}
	// Persisting the starting checkpoint also consumes the shared budget.
	if guard != nil {
		timeoutMS = h.checkRetryDispatch(ctx, job, token, guard)
		if timeoutMS == 0 {
			return nil
		}
	}
	body := struct {
		Cmd            []string          `json:"cmd"`
		Workdir        string            `json:"workdir"`
		Background     bool              `json:"background"`
		TimeoutMS      int               `json:"timeout_ms"`
		MaxOutputBytes int               `json:"max_output_bytes"`
		Env            map[string]string `json:"env,omitempty"`
	}{command, sandboxJobWorkdir(job), true, timeoutMS, api.SandboxTaskOutputMaxBytes, env}
	raw, err := h.JobClient.SandboxData(ctx, job.SandboxID, token, http.MethodPost, "/exec", nil, body)
	var res sandboxproto.ExecResult
	if err != nil || json.Unmarshal(raw, &res) != nil || res.Handle == "" {
		h.finishJob(job, api.SandboxJobFailed, dispatchJobProblem(job, err, "could not confirm sandbox command dispatch"))
		return nil //nolint:nilerr // The worker saves the job failure from its updated state.
	}
	job.Progress.Handle = res.Handle
	job.State = api.SandboxJobRunning
	if step := currentJobStep(job); step != nil {
		step.State = api.SandboxJobRunning
		if attempt := latestJobAttempt(step); attempt != nil {
			attempt.State = api.SandboxJobRunning
		}
	}
	return nil
}

func (h *Handler) pollJobCommand(ctx context.Context, job *agentstore.SandboxJob, token string) error {
	logs := &job.Progress.Logs
	page := api.SandboxMCPStreamMaxBytes
	q := url.Values{"stdout_offset": {strconv.FormatInt(logs.StdoutOffset, 10)}, "stderr_offset": {strconv.FormatInt(logs.StderrOffset, 10)},
		"max_bytes": {strconv.Itoa(page)}}
	raw, err := h.JobClient.SandboxData(ctx, job.SandboxID, token, http.MethodGet, "/exec/"+url.PathEscape(job.Progress.Handle), q, nil)
	if err != nil {
		var remote *api.APIError
		if errors.As(err, &remote) && remote.Problem.Status < http.StatusInternalServerError && remote.Problem.Status != http.StatusTooManyRequests {
			h.finishJob(job, api.SandboxJobFailed, dispatchJobProblem(job, err, "could not read the sandbox command result"))
		}
		return nil
	}
	var out sandboxproto.ExecOutput
	if json.Unmarshal(raw, &out) != nil || out.Handle != job.Progress.Handle {
		h.finishJob(job, api.SandboxJobFailed, api.ErrCapacity("the sandbox returned an unreadable command result"))
		return nil //nolint:nilerr // The worker saves the job failure from its updated state.
	}
	clipped := appendJobLogs(job, out)
	if out.Running || (len(out.Stdout) == page || len(out.Stderr) == page) && !clipped {
		return nil
	}
	// Older guests omitted zero exit codes from finished command results.
	exitCode, observed := out.Exited()
	job.Progress.ExitCodeObserved = observed
	job.Progress.ExitCode = &exitCode
	job.Progress.Signal = out.Signal
	job.Progress.TimedOut = out.TimedOut
	outcome := jobCommandOutcome(job)
	now := h.now()
	if started := job.Progress.AttemptStartedAt; started != nil {
		if outcome == api.SandboxJobFailed && (observed || out.Signal != 0) && !now.Before(*started) {
			job.Progress.FailedAttemptMS = append(job.Progress.FailedAttemptMS, now.Sub(*started).Milliseconds())
		}
		job.Progress.AttemptStartedAt = nil
	}
	finishJobStep(job, outcome, now)
	h.afterJobCommand(ctx, job, token, now, advanceJobSteps(job))
	return nil
}

func (h *Handler) afterJobCommand(ctx context.Context, job *agentstore.SandboxJob, token string, now time.Time, more bool) {
	if more {
		// Save the completed step and release the lease before another
		// dispatch. Only the guest cursors and command receipt start over.
		job.Progress.Handle = ""
		job.Progress.ExitCode, job.Progress.ExitCodeObserved, job.Progress.Signal, job.Progress.TimedOut = nil, false, 0, false
		job.Progress.Logs.StdoutOffset, job.Progress.Logs.StderrOffset = 0, 0
		job.State = api.SandboxJobReady
		return
	}
	h.collectJobOutputs(ctx, job, token)
	job.Progress.Quality = api.EvaluateSandboxJobAssertions(job.Request.Assertions, job.Progress.Outputs, job.Progress.OutputError)
	h.collectJobJUnit(ctx, job, token)
	h.endJobCommands(job, jobCommandOutcome(job), now)
}

func (h *Handler) endJobCommands(job *agentstore.SandboxJob, outcome string, now time.Time) {
	finishJobPhase(job, outcome, now)
	if len(jobArchivePaths(job)) > 0 || nextCacheSave(job) >= 0 {
		startJobPhase(job, api.SandboxJobPhaseSavingReport, now)
		job.State = api.SandboxJobArchiving
	} else {
		h.finishJob(job, outcome, nil)
	}
}

// A remote error after secret injection may contain guest-provided content.
func dispatchJobProblem(job *agentstore.SandboxJob, err error, detail string) *api.Problem {
	if len(job.Request.SecretBindings) != 0 {
		return api.ErrCapacity(detail)
	}
	return jobStepProblem(err, detail)
}

func appendJobLogs(job *agentstore.SandboxJob, out sandboxproto.ExecOutput) (clipped bool) {
	logs := &job.Progress.Logs
	limit := api.SandboxTaskOutputMaxBytes
	step := currentJobStep(job)
	if step != nil {
		// Reserve a share for later steps. Unused space carries forward.
		limit = limit * len(job.Progress.Steps) / len(job.Request.Steps)
	}
	budget := max(0, limit-len(logs.Stdout)-len(logs.Stderr))
	n := min(len(out.Stdout), budget)
	logs.Stdout = append(logs.Stdout, out.Stdout[:n]...)
	m := min(len(out.Stderr), budget-n)
	logs.Stderr = append(logs.Stderr, out.Stderr[:m]...)
	logs.StdoutOffset, logs.StderrOffset = out.StdoutOffset, out.StderrOffset
	clipped = n != len(out.Stdout) || m != len(out.Stderr)
	logs.Truncated = logs.Truncated || out.SkippedOutput || clipped
	if step != nil {
		step.StdoutBytes += n
		step.StderrBytes += m
		step.LogsTruncated = step.LogsTruncated || out.SkippedOutput || clipped
		if attempt := latestJobAttempt(step); attempt != nil {
			attempt.StdoutBytes += n
			attempt.StderrBytes += m
			attempt.LogsTruncated = attempt.LogsTruncated || out.SkippedOutput || clipped
		}
	}
	return clipped
}

func (h *Handler) saveJobArchive(ctx context.Context, job *agentstore.SandboxJob, token string) error {
	startJobPhase(job, api.SandboxJobPhaseSavingReport, h.now())
	job.State = api.SandboxJobSavingArchive
	attemptID := uuid.NewString()
	job.Progress.ArchiveAttemptSnapshotID = sandboxproto.JobArchiveSnapshotID(job.SandboxID, attemptID)
	deadline := h.now().Add(api.SandboxWorkspacePersistTimeout() + time.Minute)
	job.Progress.ArchiveAttemptDeadline = &deadline
	if err := h.Jobs.SaveSandboxJob(ctx, *job, 0, false); err != nil {
		return err
	}
	directory := path.Join(sandboxJobWorkdir(job), jobArchivePaths(job)[len(job.Progress.Artifacts)])
	archiveCtx, cancel := context.WithCancel(ctx)
	renewed := make(chan error, 1)
	go func() {
		err := h.maintainSandboxArchiveLease(archiveCtx, job.ID, job.Lease, agentstore.SandboxJobLease/3)
		renewed <- err
		if err != nil {
			cancel()
		}
	}()
	archive, err := h.persistJobWorkspace(archiveCtx, job.SandboxID, token, directory, attemptID)
	if err == nil && archive.SnapshotID != "" {
		job.Progress.Archive = &archive
	}
	cancel()
	if leaseErr := <-renewed; leaseErr != nil {
		return leaseErr
	}
	if job.Progress.Archive != nil {
		h.finishJobArchive(job)
		return nil
	}

	if ArchiveRequestUnsent(err) {
		// The control gateway has already exhausted its safe alternatives.
		h.finishJob(job, api.SandboxJobFailed, api.ErrCapacity("could not reach a sandbox compute gateway to save the job's result directory"))
		return nil
	}

	// A gateway timeout can land after the compute node committed the
	// snapshot. Give the lookup its own short budget even if the call timed out.
	lookupCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer stop()
	recovered, lookupErr := h.recoverJobArchive(lookupCtx, job)
	if recovered || lookupErr != nil {
		return lookupErr
	}

	problem := dispatchJobProblem(job, err, "could not save the sandbox job's result directory")
	if err == nil || api.TransientReadError(err) {
		// Keep the checkpoint so a different lease can recover the same
		// artifact even if the compute node has only just begun recording it.
		job.Progress.Problem = problem
		return nil
	}
	h.finishJob(job, api.SandboxJobFailed, problem)
	return nil
}

func (h *Handler) reconcileJobArchive(ctx context.Context, job *agentstore.SandboxJob) error {
	recovered, err := h.recoverJobArchive(ctx, job)
	if recovered || err != nil {
		return err
	}
	if deadline := job.Progress.ArchiveAttemptDeadline; deadline != nil && h.now().Before(*deadline) {
		return nil
	}
	problem := job.Progress.Problem
	if problem == nil {
		problem = api.ErrCapacity("could not confirm the sandbox job's result archive")
	}
	h.finishJob(job, api.SandboxJobFailed, problem)
	return nil
}

func (h *Handler) recoverJobArchive(ctx context.Context, job *agentstore.SandboxJob) (bool, error) {
	id := job.Progress.ArchiveAttemptSnapshotID
	if id == "" || job.Progress.ExitCode == nil && job.Progress.Failure == nil {
		return false, nil
	}
	snap, err := h.readySnapshot(ctx, job.AccountID, id)
	if errors.Is(err, agentstore.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if snap.SandboxID != job.SandboxID {
		return false, nil
	}
	job.Progress.Archive = &api.PersistSandboxWorkspaceResponse{
		SnapshotID: snap.ID, Bytes: snap.Bytes, SHA256: snap.SHA256, ExpiresAt: snap.ExpiresAt, EntriesUnknown: true,
	}
	h.finishJobArchive(job)
	return true, nil
}

func (h *Handler) finishJobArchive(job *agentstore.SandboxJob) {
	paths := jobArchivePaths(job)
	if len(job.Request.Artifacts) != 0 || job.Request.OnFailure != "" && jobCommandOutcome(job) == api.SandboxJobFailed {
		p := &job.Progress
		p.Artifacts = append(p.Artifacts, api.SandboxJobArtifact{Path: paths[len(p.Artifacts)], Archive: *p.Archive})
		p.Archive = nil
		p.Problem = nil
		if len(p.Artifacts) < len(paths) {
			job.State = api.SandboxJobArchiving
			return
		}
	}
	if nextCacheSave(job) >= 0 {
		job.State = api.SandboxJobArchiving
		return
	}
	finishJobPhase(job, api.SandboxJobSucceeded, h.now())
	h.finishJob(job, jobCommandOutcome(job), nil)
}

// ArchiveRequestUnsent reports failures that confirm the persist request
// cannot have started an archive at the other end.
func ArchiveRequestUnsent(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return true
	}
	// Older private control listeners return a plain mux 404.
	var problem *api.APIError
	return errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound && problem.Problem.Code == "http_error"
}

func (h *Handler) persistJobWorkspace(ctx context.Context, sandboxID, token, directory, attemptID string) (api.PersistSandboxWorkspaceResponse, error) {
	if h.PersistJobWorkspace != nil {
		return h.PersistJobWorkspace(ctx, sandboxID, token, directory, attemptID)
	}
	return h.JobClient.PersistSandboxJobArchive(ctx, sandboxID, token, directory, attemptID)
}

// Archive persistence may outlast the standard step lease. Stop the call
// if the worker cannot extend its lease or if the job was canceled.
func (h *Handler) maintainSandboxArchiveLease(ctx context.Context, id, token string, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			renewCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := h.Jobs.RenewSandboxJobLease(renewCtx, id, token)
			cancel()
			if err != nil && ctx.Err() == nil {
				return err
			}
		}
	}
}

func sandboxJobWorkdir(job *agentstore.SandboxJob) string {
	if job.Request.SnapshotID != "" {
		return "/workspace"
	}
	return job.Progress.Checkout.Workdir
}

func (h *Handler) closeJob(ctx context.Context, job *agentstore.SandboxJob) error {
	sb, err := h.Store.CloseSandbox(ctx, job.AccountID, job.SandboxID)
	if errors.Is(err, agentstore.ErrNotFound) || err == nil && agentstore.SandboxTerminal(sb.State) {
		h.recordJobMemory(ctx, job)
		finishJobPhase(job, api.SandboxJobSucceeded, h.now())
		job.State = job.Progress.FinishState
		return nil
	}
	return err
}

func jobCommandOutcome(job *agentstore.SandboxJob) string {
	if job.Progress.ExitCode != nil && *job.Progress.ExitCode == 0 && job.Progress.Signal == 0 {
		return api.SandboxJobSucceeded
	}
	return api.SandboxJobFailed
}

func (h *Handler) finishJob(job *agentstore.SandboxJob, state string, problem *api.Problem) {
	if state == api.SandboxJobFailed && job.Progress.Failure == nil {
		job.Progress.Failure = sandboxJobFailure(job, problem)
	}
	now := h.now()
	finishJobStep(job, state, now)
	job.Progress.Outcome = sandboxJobTerminalOutcome(job, state)
	finishJobPhase(job, state, now)
	startJobPhase(job, api.SandboxJobPhaseCleanup, now)
	job.State = api.SandboxJobClosing
	job.Progress.FinishState = state
	job.Progress.Problem = problem
}

func jobStepProblem(err error, fallback string) *api.Problem {
	var remote *api.APIError
	if errors.As(err, &remote) {
		return &remote.Problem
	}
	return api.ErrCapacity(fallback)
}
