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
	ErrSandboxJobWorkflowUnavailable   = errors.New("sandbox job workflow unavailable")
)

const SandboxJobLease = 3 * time.Minute

// SandboxJobProgress is the last worker checkpoint and retained log bytes.
// ExitCodeObserved distinguishes a guest receipt from the legacy inferred zero.
type SandboxJobProgress struct {
	Secrets                  []api.SandboxJobSecretBinding        `json:"secrets,omitempty"`
	Timeline                 []api.SandboxJobPhase                `json:"timeline,omitempty"`
	TimeoutSeconds           int                                  `json:"timeout_seconds,omitempty"`
	Checkout                 *api.SandboxCheckout                 `json:"checkout,omitempty"`
	Handle                   string                               `json:"handle,omitempty"`
	Logs                     api.SandboxJobLogs                   `json:"logs,omitempty"`
	ExitCode                 *int                                 `json:"exit_code,omitempty"`
	ExitCodeObserved         bool                                 `json:"exit_code_observed,omitempty"`
	Signal                   int                                  `json:"signal,omitempty"`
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
		Phase:         j.currentPhase(), Timeline: p.Timeline, Network: network,
		Repository: j.Request.Repository, SourceSnapshot: j.Request.SourceSnapshot, Checkout: p.Checkout, ExitCode: p.ExitCode, Signal: p.Signal,
		Archive: p.Archive, Failure: p.Failure, Problem: p.Problem, LogsTruncated: p.Logs.Truncated, RerunOf: j.Request.RerunOf, TimeoutSeconds: p.TimeoutSeconds, Docker: j.Request.Docker,
		CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt, ExpiresAt: j.ExpiresAt}
	if view.Done() {
		view.Outcome = p.Outcome
	}
	view.Secrets = p.Secrets
	if len(view.Secrets) == 0 {
		view.Secrets = j.Request.SecretBindings
	}
	if build := j.Request.TemplateBuild; build != nil {
		view.Template, view.TemplateBuildID = j.Request.Template, build.BuildID
	}
	return view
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
	if r.WorkspaceSource != nil {
		return j.SameWorkspaceRerun(r.RerunOf, *r.WorkspaceSource, r.Secrets) && j.Request.SnapshotID == r.SnapshotID
	}
	// Plain reruns are scoped to their parent. The parent can record its
	// effective timeout between concurrent submissions.
	if r.RerunOf != "" {
		return j.Request.RerunOf == r.RerunOf && j.Request.WorkspaceSource == nil
	}
	return j.Request.RerunOf == "" && reflect.DeepEqual(j.Request.CreateSandboxJobRequest, r.CreateSandboxJobRequest)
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
	return decodeSandboxJob(s.q.ReadSandboxJobByKey(ctx, s.pool, sqlc.ReadSandboxJobByKeyParams{AccountID: account, IdempotencyKey: key}))
}

// CreateSandboxJob admits the sandbox and job together under the account's
// existing admission lock. A retry can never admit an extra VM.
func (s *Store) CreateSandboxJob(ctx context.Context, a SandboxAdmission, key string, req SandboxJobInput, expiresAt time.Time) (job SandboxJob, err error) {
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
			return nil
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
		return err
	})
	return job, err
}

func (s *Store) SandboxJob(ctx context.Context, account, id string) (SandboxJob, error) {
	if !isUUID(id) {
		return SandboxJob{}, ErrNotFound
	}
	return decodeSandboxJob(s.q.ReadSandboxJob(ctx, s.pool, sqlc.ReadSandboxJobParams{AccountID: account, ID: id}))
}

func (s *Store) ListSandboxJobs(ctx context.Context, account string, p api.SandboxJobListParams) (api.SandboxJobList, error) {
	var out api.SandboxJobList
	limit := p.Limit
	if limit == 0 {
		limit = 50
	}
	rows, err := s.q.ListSandboxJobHistory(ctx, s.pool, sqlc.ListSandboxJobHistoryParams{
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
	for _, row := range rows {
		job, err := decodeSandboxJob(sqlc.SandboxJob{
			ID: row.ID, SandboxID: row.SandboxID, State: row.State, CancelRequested: row.CancelRequested,
			CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, ExpiresAt: row.ExpiresAt,
			Request: row.Request, Progress: row.Progress,
		}, nil)
		if err != nil {
			return api.SandboxJobList{}, err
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
		var err error
		job, err = decodeSandboxJob(s.q.CancelSandboxJob(ctx, tx, sqlc.CancelSandboxJobParams{AccountID: account, ID: id}))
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
	})
	if errors.Is(err, ErrNotFound) {
		return s.SandboxJob(ctx, account, id)
	}
	return job, err
}

func (s *Store) ClaimSandboxJob(ctx context.Context) (SandboxJob, error) {
	return s.claimSandboxJob(ctx, false)
}

// ClaimSandboxJobWithoutArchiving leaves new archive writes to other workers.
// A canceled job or a reclaimed archive write still needs timely cleanup.
func (s *Store) ClaimSandboxJobWithoutArchiving(ctx context.Context) (SandboxJob, error) {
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
		s.q.PruneSandboxJobs(ctx, s.pool),
		s.q.PruneSandboxCheckoutReceipts(ctx, s.pool),
		s.q.PruneSandboxCaptureReceipts(ctx, s.pool),
	)
}
