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
const jobStepTimeout = agentstore.SandboxJobLease - 15*time.Second

// RunJobs processes bounded steps. A reclaimed job resumes its last durable
// checkpoint, with dispatch and snapshot creation fenced before either call.
func (h *Handler) RunJobs(ctx context.Context) {
	if h.Jobs == nil || h.JobClient == nil || h.JobAccount == nil || h.Store == nil {
		return
	}
	for range 3 {
		go h.runJobLoop(ctx, h.Jobs.ClaimSandboxJob, false)
	}
	// Leave a worker available for command polling and cleanup when the
	// other workers are occupied by long archive writes.
	h.runJobLoop(ctx, h.Jobs.ClaimSandboxJobWithoutArchiving, true)
}

func (h *Handler) runJobLoop(ctx context.Context, claim func(context.Context) (agentstore.SandboxJob, error), prune bool) {
	ticker := time.NewTicker(jobStepDelay)
	defer ticker.Stop()
	var nextPrune time.Time
	for ctx.Err() == nil {
		if prune && !h.now().Before(nextPrune) {
			pruneCtx, stop := context.WithTimeout(ctx, 3*time.Second)
			err := h.Jobs.PruneSandboxJobs(pruneCtx)
			stop()
			if err == nil {
				nextPrune = h.now().Add(time.Minute)
			}
		}
		err := h.processJob(ctx, claim)
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) && !errors.Is(err, agentstore.ErrSandboxJobLeaseLost) && ctx.Err() == nil && h.Log != nil {
			h.Log.WarnContext(ctx, "process sandbox job", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ProcessJob runs one leased step. Keeping it separate from the poll loop also
// allows integration fixtures to simulate a worker restart between steps.
func (h *Handler) ProcessJob(ctx context.Context) error {
	return h.processJob(ctx, h.Jobs.ClaimSandboxJob)
}

func (h *Handler) processJob(ctx context.Context, claim func(context.Context) (agentstore.SandboxJob, error)) error {
	claimCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	job, err := claim(claimCtx)
	stop()
	if err != nil {
		return err
	}
	job.Progress.Timeline = slices.Clone(job.Progress.Timeline)
	timeout := jobStepTimeout
	if job.State == api.SandboxJobArchiving && !job.CancelRequested {
		timeout = api.SandboxWorkspacePersistTimeout()
	}
	stepCtx, cancel := context.WithTimeout(ctx, timeout)
	err = h.stepJob(stepCtx, &job)
	cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	saveCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	if err == nil {
		err = h.Jobs.SaveSandboxJob(saveCtx, job, jobStepDelay, true)
	}
	if errors.Is(err, agentstore.ErrSandboxJobLeaseLost) {
		// Release the checkpoint for teardown and discard any archive this
		// lease completed if cancellation won.
		archiveID := job.Progress.ArchiveAttemptSnapshotID
		if job.Progress.Archive != nil {
			archiveID = job.Progress.Archive.SnapshotID
		}
		return h.Jobs.ReleaseSandboxJob(saveCtx, job.ID, job.Lease, archiveID)
	}
	return err
}

func (h *Handler) stepJob(ctx context.Context, job *agentstore.SandboxJob) error {
	if job.State == api.SandboxJobQueued && len(job.Progress.Timeline) == 0 {
		started := job.CreatedAt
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
	if job.State == api.SandboxJobSavingArchive {
		return h.reconcileJobArchive(ctx, job)
	}
	if job.State == api.SandboxJobStarting {
		h.finishJob(job, api.SandboxJobFailed, api.ErrCapacity("the worker stopped while dispatching a command"))
		return nil
	}
	sb, err := h.Store.Sandbox(ctx, job.AccountID, job.SandboxID)
	if errors.Is(err, agentstore.ErrNotFound) || err == nil && (agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil) {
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
		return h.startJobCommand(ctx, job, acct, sb)
	case api.SandboxJobRunning:
		return h.pollJobCommand(ctx, job, h.view(acct, sb, true).Token)
	case api.SandboxJobArchiving:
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
	job.Progress.Secrets = secrets
	job.Progress.TimeoutSeconds = timeout
	job.State = api.SandboxJobStarting
	if err := h.Jobs.SaveSandboxJob(ctx, *job, 0, false); err != nil {
		return err
	}
	body := struct {
		Cmd            []string          `json:"cmd"`
		Workdir        string            `json:"workdir"`
		Background     bool              `json:"background"`
		TimeoutMS      int               `json:"timeout_ms"`
		MaxOutputBytes int               `json:"max_output_bytes"`
		Env            map[string]string `json:"env,omitempty"`
	}{job.Request.Command, sandboxJobWorkdir(job), true, timeout * 1000, api.SandboxTaskOutputMaxBytes, env}
	raw, err := h.JobClient.SandboxData(ctx, job.SandboxID, token, http.MethodPost, "/exec", nil, body)
	var res sandboxproto.ExecResult
	if err != nil || json.Unmarshal(raw, &res) != nil || res.Handle == "" {
		h.finishJob(job, api.SandboxJobFailed, dispatchJobProblem(job, err, "could not confirm sandbox command dispatch"))
		return nil //nolint:nilerr // The worker saves the job failure from its updated state.
	}
	job.Progress.Handle = res.Handle
	job.State = api.SandboxJobRunning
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
	clipped := appendJobLogs(logs, out)
	if out.Running || (len(out.Stdout) == page || len(out.Stderr) == page) && !clipped {
		return nil
	}
	// Older guests omitted zero exit codes from finished command results.
	exitCode, observed := out.Exited()
	job.Progress.ExitCodeObserved = observed
	job.Progress.ExitCode = &exitCode
	job.Progress.Signal = out.Signal
	outcome := jobCommandOutcome(job)
	now := h.now()
	finishJobPhase(job, outcome, now)
	if job.Request.Artifact != "" {
		startJobPhase(job, api.SandboxJobPhaseSavingReport, now)
		job.State = api.SandboxJobArchiving
	} else {
		h.finishJob(job, outcome, nil)
	}
	return nil
}

// A remote error after secret injection may contain guest-provided content.
func dispatchJobProblem(job *agentstore.SandboxJob, err error, detail string) *api.Problem {
	if len(job.Request.SecretBindings) != 0 {
		return api.ErrCapacity(detail)
	}
	return jobStepProblem(err, detail)
}

func appendJobLogs(logs *api.SandboxJobLogs, out sandboxproto.ExecOutput) (clipped bool) {
	budget := api.SandboxTaskOutputMaxBytes - len(logs.Stdout) - len(logs.Stderr)
	n := min(len(out.Stdout), budget)
	logs.Stdout = append(logs.Stdout, out.Stdout[:n]...)
	m := min(len(out.Stderr), budget-n)
	logs.Stderr = append(logs.Stderr, out.Stderr[:m]...)
	logs.StdoutOffset, logs.StderrOffset = out.StdoutOffset, out.StderrOffset
	clipped = n != len(out.Stdout) || m != len(out.Stderr)
	logs.Truncated = logs.Truncated || out.SkippedOutput || clipped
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
	directory := path.Join(sandboxJobWorkdir(job), job.Request.Artifact)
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
	if id == "" || job.Progress.ExitCode == nil {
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
		finishJobPhase(job, api.SandboxJobSucceeded, h.now())
		job.State = job.Progress.FinishState
		return nil
	}
	return err
}

func jobCommandOutcome(job *agentstore.SandboxJob) string {
	if *job.Progress.ExitCode == 0 && job.Progress.Signal == 0 {
		return api.SandboxJobSucceeded
	}
	return api.SandboxJobFailed
}

func (h *Handler) finishJob(job *agentstore.SandboxJob, state string, problem *api.Problem) {
	if state == api.SandboxJobFailed && job.Progress.Failure == nil {
		job.Progress.Failure = sandboxJobFailure(job, problem)
	}
	now := h.now()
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
