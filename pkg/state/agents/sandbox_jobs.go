package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var (
	ErrSandboxJobKeyReused             = errors.New("sandbox job key used for a different request")
	ErrSandboxTemplateBuildUnavailable = errors.New("sandbox job template build is unavailable")
	ErrSandboxJobLeaseLost             = errors.New("sandbox job lease lost or cancelled")
	ErrSandboxJobGroupBusy             = errors.New("sandbox job concurrency group busy")
	ErrSandboxJobWorkflowUnavailable   = errors.New("sandbox job workflow unavailable")
)

const SandboxJobLease = 3 * time.Minute

// SandboxJobProgress is the last worker checkpoint and retained log bytes.
// ExitCodeObserved distinguishes a guest receipt from the legacy inferred zero.
type SandboxJobProgress struct {
	JUnit            *SandboxJobJUnit           `json:"junit,omitempty"`
	AttemptStartedAt *time.Time                 `json:"attempt_started_at,omitempty"`
	FailedAttemptMS  []int64                    `json:"failed_attempt_ms,omitempty"`
	InputsPrepared   bool                       `json:"inputs_prepared,omitempty"`
	Queue            *api.SandboxJobQueue       `json:"queue,omitempty"`
	Quality          *api.SandboxJobQuality     `json:"quality,omitempty"`
	Outputs          api.SandboxJobOutputs      `json:"outputs,omitempty"`
	OutputError      string                     `json:"output_error,omitempty"`
	Memory           *api.SandboxJobMemoryUsage `json:"memory,omitempty"`
	// Steps holds dispatched commands in order, including any active one.
	// Output bytes live only in Logs, concatenated in the same order.
	Steps            []api.SandboxJobStepResult    `json:"steps,omitempty"`
	Artifacts        []api.SandboxJobArtifact      `json:"artifacts,omitempty"`
	Cache            []SandboxJobCacheProgress     `json:"cache,omitempty"`
	CacheAttempt     int                           `json:"cache_attempt,omitempty"` // One-based while saving.
	Secrets          []api.SandboxJobSecretBinding `json:"secrets,omitempty"`
	Timeline         []api.SandboxJobPhase         `json:"timeline,omitempty"`
	TimeoutSeconds   int                           `json:"timeout_seconds,omitempty"`
	Checkout         *api.SandboxCheckout          `json:"checkout,omitempty"`
	Handle           string                        `json:"handle,omitempty"`
	Logs             api.SandboxJobLogs            `json:"logs,omitempty"`
	ExitCode         *int                          `json:"exit_code,omitempty"`
	ExitCodeObserved bool                          `json:"exit_code_observed,omitempty"`
	Signal           int                           `json:"signal,omitempty"`
	// TimedOut marks a command the guest stopped at its time limit, so the
	// failure says so instead of naming the signal that stopped it.
	TimedOut                 bool                                 `json:"timed_out,omitempty"`
	Archive                  *api.PersistSandboxWorkspaceResponse `json:"archive,omitempty"`
	ArchiveAttemptSnapshotID string                               `json:"archive_attempt_snapshot_id,omitempty"`
	ArchiveAttemptDeadline   *time.Time                           `json:"archive_attempt_deadline,omitempty"`
	Failure                  *api.SandboxJobFailure               `json:"failure,omitempty"`
	Outcome                  *api.SandboxJobOutcome               `json:"outcome,omitempty"`
	Problem                  *api.Problem                         `json:"problem,omitempty"`
	FinishState              string                               `json:"finish_state,omitempty"`
}

// SandboxJobInput is the stored submission. RerunOf binds a rerun's
// idempotency key to the original job even when both requests pin the same SHA.
type SandboxJobInput struct {
	api.CreateSandboxJobRequest
	UsageViolations       []api.SandboxPipelineUsageViolation `json:"usage_violations,omitempty"`
	reuseTTLSeconds       int                                 // Derived only from the locked plan at admission.
	PipelineDecision      *api.SandboxPipelineDecision        `json:"pipeline_decision,omitempty"`
	PipelineArtifactBytes int64                               `json:"pipeline_artifact_bytes,omitempty"`
	AdmittedRAMMB         int                                 `json:"admitted_ram_mb,omitempty"`
	WorkflowStage         *SandboxJobStageLink                `json:"workflow_stage,omitempty"`
	PullRequest           *SandboxJobPullRequestLink          `json:"pull_request,omitempty"`
	// GitHubEvent is what the job's commands learn about the event. It says
	// nothing about the request's identity, so SameRequest leaves it out.
	GitHubEvent *SandboxJobGitHubEvent `json:"github_event,omitempty"`
	// Matrix is the trigger combination the job runs, as NAME=value,NAME=value.
	Matrix                   string                         `json:"matrix,omitempty"`
	PreviousOutputs          api.SandboxJobOutputs          `json:"previous_outputs,omitempty"`
	Definition               *api.SandboxJobDefinitionRef   `json:"definition,omitempty"`
	RequestedRevision        int                            `json:"requested_revision,omitempty"`
	SecretBindings           []api.SandboxJobSecretBinding  `json:"secret_bindings,omitempty"`
	EffectiveNetwork         *api.SandboxNetwork            `json:"effective_network,omitempty"`
	TemplateID               string                         `json:"template_id,omitempty"`
	TemplateBuild            *SandboxJobTemplateBuild       `json:"template_build,omitempty"`
	RerunOf                  string                         `json:"rerun_of,omitempty"`
	WorkspaceStartSnapshotID string                         `json:"workspace_start_snapshot_id,omitempty"`
	WorkspaceSource          *api.SandboxJobWorkspaceSource `json:"workspace_source,omitempty"`
	WorkspaceCheckout        *api.SandboxCheckout           `json:"workspace_checkout,omitempty"`
	SourceSnapshot           *api.SandboxSnapshot           `json:"source_snapshot,omitempty"`
}

// SandboxJobGitHubEvent describes the GitHub event or schedule behind a job.
type SandboxJobGitHubEvent struct {
	Name    string `json:"name,omitempty"`
	Ref     string `json:"ref,omitempty"`
	BaseRef string `json:"base_ref,omitempty"`
	// Repository and SHA name the original's commit in a rerun, which may start
	// from a workspace in place of a checkout.
	Repository string `json:"repository,omitempty"`
	SHA        string `json:"sha,omitempty"`
}

type SandboxJob struct {
	ID, AccountID, SandboxID, State, Lease string
	CreatedAt, UpdatedAt, ExpiresAt        time.Time
	CancelRequested                        bool
	Request                                SandboxJobInput
	Progress                               SandboxJobProgress
}

func (j SandboxJob) View() api.SandboxJob {
	p := j.Progress
	network := j.Request.EffectiveNetwork
	if network == nil {
		// Jobs created before network selection used registry egress.
		network = &api.SandboxNetwork{Mode: api.SandboxNetworkRegistries}
	}
	view := api.SandboxJob{ID: j.ID, SandboxID: j.SandboxID, State: j.State, CancelRequested: j.CancelRequested,
		WorkflowRunID: j.Request.WorkflowRunID,
		RAMMB:         j.Request.AdmittedRAMMB,
		Matrix:        api.SandboxJobMatrixValues(j.Request.Matrix),
		Definition:    j.Request.Definition, Outputs: p.Outputs, OutputError: p.OutputError,
		Concurrency: j.Request.Concurrency, Queue: p.Queue, Quality: p.Quality,
		Phase: j.currentPhase(), Timeline: p.Timeline, Network: network, Steps: j.StepResults(), Artifacts: p.Artifacts,
		Repository: j.Request.Repository, SourceSnapshot: j.Request.SourceSnapshot, Checkout: p.Checkout, ExitCode: p.ExitCode, Signal: p.Signal, TimedOut: p.TimedOut,
		Archive: p.Archive, Failure: p.Failure, Problem: p.Problem, LogsTruncated: p.Logs.Truncated, RerunOf: j.Request.RerunOf, TimeoutSeconds: p.TimeoutSeconds, Docker: j.Request.Docker,
		CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt, ExpiresAt: j.ExpiresAt}
	if stage := j.Request.WorkflowStage; stage != nil {
		view.WorkflowRunID, view.WorkflowStep = stage.RunID, stage.StepName
		view.InfrastructureRetry = stage.InfrastructureRetry
	}
	for _, entry := range p.Cache {
		view.Cache = append(view.Cache, entry.Result)
	}
	if view.Done() {
		view.Outcome = p.Outcome
		if len(p.Timeline) > 0 || p.Memory != nil {
			view.Usage = &api.SandboxJobUsage{Memory: p.Memory}
			for _, phase := range p.Timeline {
				if phase.FinishedAt == nil {
					continue
				}
				ms := max(int64(0), phase.FinishedAt.Sub(phase.StartedAt).Milliseconds())
				switch phase.Name {
				case api.SandboxJobPhaseProvisioning:
					view.Usage.ProvisioningMS = ms
				case api.SandboxJobPhaseCommand:
					view.Usage.CommandMS = ms
				}
			}
		}
	}
	if len(view.Artifacts) > 0 {
		// The original archive field remains usable by single-report clients.
		view.Archive = &view.Artifacts[0].Archive
	}
	view.Secrets = p.Secrets
	if len(view.Secrets) == 0 {
		view.Secrets = j.Request.SecretBindings
	}
	if build := j.Request.TemplateBuild; build != nil {
		view.Template, view.TemplateBuildID = j.Request.Template, build.BuildID
	}
	if view.Done() {
		view.Diagnostic = j.diagnose(view)
	}
	return view
}

// StepResults includes unstarted steps without storing a second copy of the
// plan in progress. A job that has left the command phase cannot start more.
func (j SandboxJob) StepResults() []api.SandboxJobStepResult {
	if len(j.Request.Steps) == 0 {
		return nil
	}
	results := make([]api.SandboxJobStepResult, len(j.Request.Steps))
	copy(results, j.Progress.Steps)
	state := api.SandboxJobStepSkipped
	switch j.State {
	case api.SandboxJobQueued, api.SandboxJobReady, api.SandboxJobStarting, api.SandboxJobRunning:
		state = api.SandboxJobStepPending
	}
	for i := len(j.Progress.Steps); i < len(results); i++ {
		step := j.Request.Steps[i]
		results[i] = api.SandboxJobStepResult{Name: step.Name, State: state, TimeoutSeconds: step.TimeoutSeconds}
	}
	return results
}

func (j SandboxJob) currentPhase() string {
	timeline := j.Progress.Timeline
	if len(timeline) != 0 {
		phase := timeline[len(timeline)-1]
		if phase.FinishedAt == nil {
			return phase.Name
		}
	}
	switch j.State {
	case api.SandboxJobQueued:
		if q := j.Progress.Queue; q != nil && q.EndedAt == nil {
			return api.SandboxJobPhaseWaiting
		}
		return api.SandboxJobPhaseProvisioning
	case api.SandboxJobReady, api.SandboxJobStarting, api.SandboxJobRunning:
		return api.SandboxJobPhaseCommand
	case api.SandboxJobArchiving, api.SandboxJobSavingArchive:
		return api.SandboxJobPhaseSavingReport
	case api.SandboxJobClosing:
		return api.SandboxJobPhaseCleanup
	default:
		return ""
	}
}

func (j SandboxJob) SameRequest(r SandboxJobInput) bool {
	if r.WorkflowStage != nil || j.Request.WorkflowStage != nil {
		return r.WorkflowStage != nil && j.Request.WorkflowStage != nil && *r.WorkflowStage == *j.Request.WorkflowStage
	}
	// A manual rerun keeps the link, and is told apart by its parent below.
	if r.RerunOf == "" && (r.PullRequest != nil || j.Request.PullRequest != nil) {
		return j.Request.RerunOf == "" && r.PullRequest != nil && j.Request.PullRequest != nil && *r.PullRequest == *j.Request.PullRequest
	}
	if r.WorkspaceSource != nil {
		return j.SameWorkspaceRerun(r.RerunOf, *r.WorkspaceSource, r.Secrets) && j.Request.SnapshotID == r.SnapshotID
	}
	// Plain reruns are scoped to their parent. The parent can record its
	// effective timeout between concurrent submissions.
	if r.RerunOf != "" {
		return j.Request.RerunOf == r.RerunOf && j.Request.WorkspaceSource == nil
	}
	if r.Definition != nil || j.Request.Definition != nil {
		// Replaying "latest" after a PUT must recover the original execution.
		// Compare the caller's source and requested revision, never today's spec.
		return j.Request.RerunOf == "" && r.Definition != nil && j.Request.Definition != nil &&
			j.Request.Definition.Name == r.Definition.Name && j.Request.RequestedRevision == r.RequestedRevision &&
			j.Request.SandboxCheckoutRequest == r.SandboxCheckoutRequest && j.Request.SnapshotID == r.SnapshotID
	}
	return j.Request.RerunOf == "" && j.Request.SamePlan(r.CreateSandboxJobRequest)
}

// nilSecretRefs lets an empty list equal a missing one.
func nilSecretRefs(refs []api.SandboxJobSecretRef) []api.SandboxJobSecretRef {
	if len(refs) == 0 {
		return nil
	}
	return refs
}

func (j SandboxJob) SameWorkspaceRerun(origin string, source api.SandboxJobWorkspaceSource, secrets []api.SandboxJobSecretRef) bool {
	return j.Request.RerunOf == origin && j.Request.WorkspaceSource != nil &&
		*j.Request.WorkspaceSource == source && reflect.DeepEqual(nilSecretRefs(j.Request.Secrets), nilSecretRefs(secrets))
}

func decodeSandboxJob(row sqlc.SandboxJob, err error) (SandboxJob, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxJob{}, ErrNotFound
	}
	if err != nil {
		return SandboxJob{}, err
	}
	j := SandboxJob{
		ID: row.ID.String(), AccountID: row.AccountID.String(), SandboxID: row.SandboxID.String(),
		State: row.State, Lease: row.LeaseToken.String, CreatedAt: row.CreatedAt.Time,
		UpdatedAt: row.UpdatedAt.Time, ExpiresAt: row.ExpiresAt.Time, CancelRequested: row.CancelRequested,
	}
	if err := json.Unmarshal(row.Request, &j.Request); err != nil {
		return SandboxJob{}, fmt.Errorf("decode sandbox job request: %w", err)
	}
	if err := json.Unmarshal(row.Progress, &j.Progress); err != nil {
		return SandboxJob{}, fmt.Errorf("decode sandbox job progress: %w", err)
	}
	return j, nil
}

func (s *Store) SandboxJobByKey(ctx context.Context, account, key string) (SandboxJob, error) {
	job, err := decodeSandboxJob(s.q.ReadSandboxJobByKey(ctx, s.pool, sqlc.ReadSandboxJobByKeyParams{AccountID: account, IdempotencyKey: key}))
	if err == nil {
		err = s.loadJobQueue(ctx, s.pool, &job)
	}
	return job, err
}

// CreateSandboxJob admits the sandbox and job together under the account's
// existing admission lock. A retry can never admit an extra VM.
func (s *Store) CreateSandboxJob(ctx context.Context, a SandboxAdmission, key string, req SandboxJobInput, expiresAt time.Time) (job SandboxJob, err error) {
	var previous string
	deadline := time.Now().Add(api.SandboxJobGroupWaitSec * time.Second)
	for {
		job, err = s.admitSandboxJob(ctx, a, key, req, expiresAt, &previous)
		if err != nil || job.ID != "" || previous == "" {
			return job, err
		}
		// Cancellation committed. Never hold the account lock or a database
		// connection while waiting for the worker to release capacity.
		if !time.Now().Before(deadline) {
			return job, ErrSandboxJobGroupBusy
		}
		select {
		case <-ctx.Done():
			return job, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (s *Store) admitSandboxJob(ctx context.Context, a SandboxAdmission, key string, req SandboxJobInput, expiresAt time.Time, previous *string) (job SandboxJob, err error) {
	var deferred bool
	labels, err := json.Marshal(nonNilLabels(a.Labels))
	if err != nil {
		return job, err
	}
	err = s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		account := a.AccountID
		existing, err := decodeSandboxJob(s.q.ReadSandboxJobByKey(ctx, tx, sqlc.ReadSandboxJobByKeyParams{AccountID: account, IdempotencyKey: key}))
		if err == nil {
			if !existing.SameRequest(req) {
				return ErrSandboxJobKeyReused
			}
			job = existing
			return s.loadJobQueue(ctx, tx, &job)
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		if req.WorkflowRunID != "" {
			_, err := s.q.LockSandboxJobWorkflow(ctx, tx, sqlc.LockSandboxJobWorkflowParams{
				RunID: req.WorkflowRunID, AccountID: account,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrSandboxJobWorkflowUnavailable
			}
			if err != nil {
				return err
			}
		}
		var wasWaiting bool
		if stage := req.WorkflowStage; stage != nil {
			if key != stage.Key() {
				return ErrSandboxJobKeyReused
			}
			wasWaiting, err = s.q.CheckSandboxWorkflowStage(ctx, tx, sqlc.CheckSandboxWorkflowStageParams{AccountID: account, EventName: stage.EventName(), InfrastructureRetry: int32(stage.InfrastructureRetry)})
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrWorkflowStageInactive
				}
				return err
			}
		}
		req.AdmittedRAMMB = a.RAMMB
		var digest string
		var admittedOn pgtype.Date
		if req.WorkflowStage != nil {
			report, reserveErr := s.checkPipelineReservation(ctx, tx, account, &req)
			if reserveErr != nil && !errors.Is(reserveErr, ErrSandboxPipelineBudget) {
				return reserveErr
			}
			if req.reuseTTLSeconds > 0 {
				job, digest, err = s.matchPipelineJob(ctx, tx, a, req)
				if err == nil && job.ID != "" && wasWaiting {
					return s.setPipelineWait(ctx, tx, account, req.WorkflowStage, "")
				}
				if err != nil || job.ID != "" {
					return err
				}
			}
			if reserveErr != nil {
				return reserveErr
			}
			admittedOn, err = s.checkDailyAdmission(ctx, tx, account, report, &req)
			if err != nil {
				return err
			}
			// Group policies have their own replacement and FIFO semantics.
			// An ungrouped stage can wait without creating a session or job.
			if req.Concurrency == nil {
				capacity, err := s.pipelineCapacity(ctx, tx, account)
				if err != nil {
					return err
				}
				if capacity.Pressure != "available" {
					deferred = true
					return s.setPipelineWait(ctx, tx, account, req.WorkflowStage, capacity.Pressure)
				}
			}
			if wasWaiting {
				if err := s.setPipelineWait(ctx, tx, account, req.WorkflowStage, ""); err != nil {
					return err
				}
			}
		}
		var waitSeconds int
		if c := req.Concurrency; c != nil {
			pending, pendingErr := s.q.PendingSandboxJobGroup(ctx, tx, sqlc.PendingSandboxJobGroupParams{AccountID: account, GroupName: c.Group})
			if pendingErr != nil && !errors.Is(pendingErr, pgx.ErrNoRows) {
				return pendingErr
			}
			active, err := s.q.ActiveSandboxJobGroup(ctx, tx, sqlc.ActiveSandboxJobGroupParams{AccountID: account, GroupName: c.Group})
			switch {
			case errors.Is(err, pgx.ErrNoRows) && pendingErr != nil:
				// The group is free. Continue under the same admission lock.
			case err != nil && !errors.Is(err, pgx.ErrNoRows):
				return err
			case c.Waits():
				// Mixed queues would allow a later submission to discard FIFO work.
				if pendingErr == nil && pending.Policy != c.Policy {
					return ErrSandboxJobGroupBusy
				}
				if pendingErr == nil && c.Policy == api.SandboxJobLatestOnly {
					if _, err := s.stopWaitingJob(ctx, tx, account, pending.JobID, "superseded"); err != nil {
						return err
					}
				}
				waitSeconds = c.QueueTimeoutSeconds
				if waitSeconds == 0 {
					waitSeconds = api.SandboxJobQueueTimeoutDefaultSec
				}
				if waitSeconds < 1 || waitSeconds > api.SandboxJobQueueTimeoutMaxSec {
					return api.ErrValidation("invalid queue timeout")
				}
				allowance := time.Duration(waitSeconds) * time.Second
				a.ExpiresAt = a.ExpiresAt.Add(allowance)
				expiresAt = expiresAt.Add(allowance)
			case pendingErr == nil || c.BusyPolicy() != api.SandboxJobCancelInProgress || *previous != "" && active.ID != *previous:
				// A competing submitter may have won while this request waited.
				return ErrSandboxJobGroupBusy
			default:
				*previous = active.ID
				if active.CancelRequested || active.State == api.SandboxJobClosing {
					return nil
				}
				return s.cancelJobLocked(ctx, tx, account, active.ID, &SandboxJob{})
			}
		}
		if a.WorkspaceSnapshotID != "" {
			if !isUUID(a.WorkspaceSnapshotID) {
				return ErrSnapshotUnavailable
			}
			until, err := s.q.RetainLiveSandboxJobSource(ctx, tx, sqlc.RetainLiveSandboxJobSourceParams{
				AccountID: account, SnapshotID: a.WorkspaceSnapshotID,
				SandboxExpiresAt: pgtype.Timestamptz{Time: a.ExpiresAt, Valid: true},
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrSnapshotUnavailable
			}
			if err != nil {
				return fmt.Errorf("retain sandbox job source: %w", err)
			}
			if req.SourceSnapshot != nil {
				source := *req.SourceSnapshot
				source.ExpiresAt = until.Time.UTC()
				req.SourceSnapshot = &source
			}
		}
		request, err := json.Marshal(req)
		if err != nil {
			return err
		}
		id, err := s.insertSandbox(ctx, tx, a, labels)
		if err != nil {
			return err
		}
		job, err = decodeSandboxJob(s.q.InsertSandboxJob(ctx, tx, sqlc.InsertSandboxJobParams{
			AccountID: account, SandboxID: id, IdempotencyKey: key, Request: request, ExpiresAt: pgtype.Timestamptz{Time: expiresAt, Valid: true},
		}))
		if stage := req.WorkflowStage; err == nil && stage != nil {
			var n int64
			n, err = s.q.StartSandboxPipelineAttempt(ctx, tx, sqlc.StartSandboxPipelineAttemptParams{
				AccountID: account, AdmittedOn: admittedOn, Reservation: req.computeReservation(),
				RunID: stage.RunID, Generation: int32(stage.Generation), StepName: stage.StepName, JobID: job.ID,
			})
			if err == nil && n != 1 {
				return ErrWorkflowStageInactive
			}
		}
		if err == nil && digest != "" {
			err = s.recordPipelineReceipt(ctx, tx, account, req, job.ID, digest, api.SandboxPipelineExecuted)
		}
		if err == nil && waitSeconds != 0 {
			if _, err = s.q.EnqueueSandboxJob(ctx, tx, sqlc.EnqueueSandboxJobParams{AccountID: account, JobID: job.ID, SandboxID: id, GroupName: req.Concurrency.Group, TimeoutSec: int32(waitSeconds)}); err != nil {
				return err
			}
			return s.loadJobQueue(ctx, tx, &job)
		}
		return err
	})
	if err == nil && deferred {
		return job, ErrSandboxPipelineWaiting
	}
	return job, err
}

func (s *Store) SandboxJob(ctx context.Context, account, id string) (SandboxJob, error) {
	if !isUUID(id) {
		return SandboxJob{}, ErrNotFound
	}
	job, err := decodeSandboxJob(s.q.ReadSandboxJob(ctx, s.pool, sqlc.ReadSandboxJobParams{AccountID: account, ID: id}))
	if err == nil {
		err = s.loadJobQueue(ctx, s.pool, &job)
	}
	return job, err
}

func (s *Store) ListSandboxJobs(ctx context.Context, account string, p api.SandboxJobListParams) (api.SandboxJobList, error) {
	var out api.SandboxJobList
	limit := p.Limit
	if limit == 0 {
		limit = 50
	}
	rows, err := s.q.ListSandboxJobHistory(ctx, s.pool, sqlc.ListSandboxJobHistoryParams{
		Definition: p.Definition, Revision: int32(p.Revision),
		AccountID: account, Repository: p.Repository, State: p.State, BeforeID: p.Before, PageSize: int32(limit + 1),
	})
	if err != nil {
		return out, err
	}
	if len(rows) > limit {
		out.NextBefore = rows[limit-1].ID.String()
		rows = rows[:limit]
	}
	out.Items = make([]api.SandboxJob, 0, len(rows))
	var positions map[string]*api.SandboxJobQueue
	for _, row := range rows {
		job, err := decodeSandboxJob(sqlc.SandboxJob{
			ID: row.ID, SandboxID: row.SandboxID, State: row.State, CancelRequested: row.CancelRequested,
			CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, ExpiresAt: row.ExpiresAt,
			Request: row.Request, Progress: row.Progress,
		}, nil)
		if err != nil {
			return api.SandboxJobList{}, err
		}
		if job.mayBeWaiting() {
			if positions == nil {
				positions, err = s.waitPositions(ctx, s.pool, account)
				if err != nil {
					return api.SandboxJobList{}, err
				}
			}
			job.Progress.Queue = positions[job.ID]
		}
		out.Items = append(out.Items, job.View())
	}
	return out, nil
}

func (s *Store) CancelSandboxJob(ctx context.Context, account, id string) (SandboxJob, error) {
	if !isUUID(id) {
		return SandboxJob{}, ErrNotFound
	}
	var job SandboxJob
	err := s.locked(ctx, account, func(tx pgx.Tx) error {
		return s.cancelJobLocked(ctx, tx, account, id, &job)
	})
	if errors.Is(err, ErrNotFound) {
		return s.SandboxJob(ctx, account, id)
	}
	return job, err
}

func (s *Store) cancelJobLocked(ctx context.Context, tx pgx.Tx, account, id string, job *SandboxJob) error {
	waiting, waitErr := s.stopWaitingJob(ctx, tx, account, id, "cancelled")
	if waitErr == nil {
		*job = waiting
		return nil
	}
	if !errors.Is(waitErr, pgx.ErrNoRows) {
		return waitErr
	}
	var err error
	*job, err = decodeSandboxJob(s.q.CancelSandboxJob(ctx, tx, sqlc.CancelSandboxJobParams{AccountID: account, ID: id}))
	if err != nil {
		return err
	}
	archiveID := job.Progress.ArchiveAttemptSnapshotID
	if job.State != api.SandboxJobSavingArchive || !isUUID(archiveID) {
		return nil
	}

	// Share the reservation lock so cancellation either fences the
	// existing archive or prevents it from being reserved later.
	if _, err := s.q.RequestSandboxSnapshotDelete(ctx, tx, sqlc.RequestSandboxSnapshotDeleteParams{
		AccountID: account, SnapshotID: archiveID,
	}); err != nil {
		return fmt.Errorf("cancel sandbox job archive: %w", err)
	}
	return s.q.PutSandboxWorkspaceCancellation(ctx, tx, sqlc.PutSandboxWorkspaceCancellationParams{
		AccountID: account, CancellationKey: SandboxWorkspaceCancellationKey(archiveID),
	})
}

func (s *Store) ClaimSandboxJob(ctx context.Context) (SandboxJob, error) {
	return s.claimSandboxJob(ctx, false)
}

// ClaimSandboxJobWithoutArchiving leaves new archive writes to other workers.
// A canceled job or a reclaimed archive write still needs timely cleanup.
func (s *Store) ClaimSandboxJobWithoutArchiving(ctx context.Context) (SandboxJob, error) {
	if err := s.advanceJobQueue(ctx); err != nil {
		return SandboxJob{}, err
	}
	return s.claimSandboxJob(ctx, true)
}

func (s *Store) claimSandboxJob(ctx context.Context, skipArchiving bool) (SandboxJob, error) {
	job, err := decodeSandboxJob(s.q.ClaimSandboxJob(ctx, s.pool, sqlc.ClaimSandboxJobParams{
		Token: uuid.NewString(), LeaseSeconds: int32(SandboxJobLease / time.Second), SkipArchiving: skipArchiving,
	}))
	if err != nil || job.Request.WorkflowRunID == "" || job.CancelRequested || job.State == api.SandboxJobClosing {
		return job, err
	}
	// A durable worker, independent of the workflow VM, checks before each
	// phase. Use the ordinary cancellation fence, including archive cleanup.
	// This is a read of the parent, not a lock: the terminal save and the
	// cancellation fence each lock the parent in their own transaction.
	_, err = s.q.LockSandboxJobWorkflow(ctx, s.pool, sqlc.LockSandboxJobWorkflowParams{
		RunID: job.Request.WorkflowRunID, AccountID: job.AccountID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return s.CancelSandboxJob(ctx, job.AccountID, job.ID)
	}
	if err != nil {
		// The caller drops a job it could not claim. Give the lease back so
		// another worker picks the job up now, not after the lease expires.
		// Use a fresh deadline: the check may have failed on ctx itself.
		release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, releaseErr := s.q.ReleaseSandboxJob(release, s.pool, sqlc.ReleaseSandboxJobParams{JobID: job.ID, Token: job.Lease}); releaseErr != nil && !errors.Is(releaseErr, pgx.ErrNoRows) {
			err = errors.Join(err, fmt.Errorf("release sandbox job %s: %w", job.ID, releaseErr))
		}
		return SandboxJob{}, fmt.Errorf("check sandbox job %s workflow: %w", job.ID, err)
	}
	return job, nil
}

// RenewSandboxJobLease extends ownership of an in-flight archive write.
func (s *Store) RenewSandboxJobLease(ctx context.Context, id, token string) error {
	rows, err := s.q.RenewSandboxJobLease(ctx, s.pool, sqlc.RenewSandboxJobLeaseParams{
		JobID: id, Token: token, LeaseSeconds: int32(SandboxJobLease / time.Second),
	})
	if err == nil && rows != 1 {
		return ErrSandboxJobLeaseLost
	}
	return err
}

// SaveSandboxJob checkpoints the phase under the current lease and checks that
// the worker's view of cancellation still matches the row.
func (s *Store) SaveSandboxJob(ctx context.Context, j SandboxJob, delay time.Duration, release bool) error {
	if j.State == api.SandboxJobSucceeded && len(j.Progress.Cache) > 0 {
		return s.finishCachedJob(ctx, j, delay, release)
	}
	return s.saveJob(ctx, s.pool, j, delay, release)
}

func (s *Store) saveJob(ctx context.Context, db sqlc.DBTX, j SandboxJob, delay time.Duration, release bool) error {
	progress, err := json.Marshal(j.Progress)
	if err != nil {
		return err
	}
	params := sqlc.SaveSandboxJobParams{
		JobID: j.ID, Token: j.Lease, NewState: j.State, NewProgress: progress,
		DelaySeconds: int32(delay / time.Second), Release: release, CancelRequested: j.CancelRequested,
	}
	save := func(db sqlc.DBTX) error {
		rows, err := s.q.SaveSandboxJob(ctx, db, params)
		if err == nil && rows != 1 {
			return ErrSandboxJobLeaseLost
		}
		return err
	}
	run := j.Request.WorkflowRunID
	if run == "" || !j.View().Done() {
		return save(s.pool)
	}
	// Lock the parent first, as event waits do. A stale lease cannot signal,
	// and a terminal job cannot commit without its active parent's event.
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, lockErr := s.q.LockSandboxJobWorkflow(ctx, tx, sqlc.LockSandboxJobWorkflowParams{
			RunID: run, AccountID: j.AccountID,
		})
		stopped := errors.Is(lockErr, pgx.ErrNoRows)
		if lockErr != nil && !stopped {
			return lockErr
		}
		if err := save(tx); err != nil {
			return err
		}
		if stopped {
			return nil // The workflow already stopped. Never revive it.
		}
		return s.q.SignalSandboxJobWorkflow(ctx, tx, sqlc.SignalSandboxJobWorkflowParams{RunID: run, JobID: j.ID})
	})
}

// ReleaseSandboxJob leaves the phase and progress intact. A completed archive
// from this lease is discarded if cancellation won the checkpoint.
func (s *Store) ReleaseSandboxJob(ctx context.Context, id, token, archiveID string) error {
	if !isUUID(archiveID) {
		archiveID = ""
	}
	_, err := s.q.ReleaseSandboxJob(ctx, s.pool, sqlc.ReleaseSandboxJobParams{JobID: id, Token: token, ArchiveID: archiveID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSandboxJobLeaseLost
	}
	return err
}

// SandboxCheckoutReceiptPrefix identifies short-lived checkout provenance
// in the shared idempotency table.
const SandboxCheckoutReceiptPrefix = "sandbox checkout root\n"

func (s *Store) PruneSandboxJobs(ctx context.Context) error {
	return errors.Join(
		s.q.PruneSandboxPipelineDailyUsage(ctx, s.pool),
		s.q.PruneSandboxJobs(ctx, s.pool),
		s.q.PruneSandboxJobPullRequestRuns(ctx, s.pool, api.SandboxJobPullRequestRecordDays),
		s.q.PruneSandboxCheckoutReceipts(ctx, s.pool),
		s.q.PruneSandboxCaptureReceipts(ctx, s.pool),
		s.pruneSandboxCachePolicies(ctx),
	)
}
