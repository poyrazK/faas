// jobs.go is the ADR-099 / issue #1184 Workstream A foundation layer
// for run-to-completion jobs. Three tables (jobs / job_runs / job_tasks)
// land across migrations 00255, 00256, 00257, 00571, 00572, 00574, 00575,
// 00576, 00577, 00578 — this file defines the Go-side domain types + the
// JobStore sub-interface that PgStore and MemStore satisfy.
//
// Conventions mirror the cron / trigger sub-surfaces in this package:
//   - raw SQL via the cron-pattern (queries.sql is for sqlc; jobs is a
//     later-cluster add and rides the raw-SQL path until PR-B fences
//     carve sqlc queries out of queries.sql);
//   - quota errors carry the trip-scope + observed/limit pair so apid
//     can render a precise copy;
//   - all nullable columns surface as *string / *int / *time.Time so
//     "unset" stays distinguishable from "zero".
//
// The CRUD surface stays narrow: apid owns POST/PATCH/DELETE on jobs
// (customer intent), schedd owns the dispatch tick (claim + mark + retry),
// and the reaper owns the stuck-task recovery path. Anything that crosses
// the boundary between those three lands here so the API is testable in
// isolation from both PgStore and MemStore.
package state

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/onebox-faas/faas/pkg/workpolicy"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// --- Domain types (mirrors schema in migrations/00255, 00256, 00257,
//     00571, 00572, 00574, 00575, 00576, 00577, 00578) --------------

// Job is one row of public.jobs (migrations/00255 + 00572 for command and
// the image-materialization columns added by the Epic #1184 follow-up).
// Kind is the closed vocabulary ('batch' | 'recurring' | 'image_run') enforced by the
// jobs_kind_check and schedule-kind constraints; Status is ('active' | 'paused' | 'deleted')
// enforced by jobs_status_check. EnvOverrides is jsonb so the customer-
// facing knob is open-vocabulary; Command is the OCI entrypoint added
// by 00572 (text[], capped at 64 entries by jobs_command_min_chk).
//
// All UUID columns are exposed as string to match the Cron precedent
// (Cron.ID is string; the pgx conversion lives inside PgStore).
type Job struct {
	// EnvironmentGitSourceID retains the exact owning binding after detach.
	// It is internal authority, separate from the historical workload intent.
	EnvironmentGitSourceID string `json:"-"`
	SchedulePolicy         *workpolicy.SchedulePolicy
	FailureRules           *workpolicy.FailureRules
	ScheduleRevision       int64
	ID                     string
	AccountID              string
	Kind                   string // 'batch' | 'recurring' | 'image_run' (ADR-1161)
	Name                   string
	ImageRef               string
	RAMMB                  int
	TaskTimeoutS           int
	MaxParallelism         int
	RetryMax               int
	EnvOverrides           json.RawMessage
	Status                 string // 'active' | 'paused' | 'deleted'
	CronSchedule           string
	CronTimezone           string
	LastScheduledAt        *time.Time
	CreatedAt              time.Time
	UpdatedAt              time.Time
	Command                []string // migrations/00572
	// ImageResolvedDigest is the immutable OCI manifest digest selected from
	// ImageRef by imaged. Source-backed GitOps Jobs instead record an explicit
	// gregale-deployment:<UUID> identity, never an invented OCI digest. Empty
	// until materialization or qualified graph activation succeeds.
	ImageResolvedDigest string
	// ImageStorageKey is the immutable ext4 artifact consumed by vmmd. New
	// materializations use a per-attempt key; legacy verified artifacts may
	// still use jobs/<job-id>.ext4. It is populated atomically with ready.
	ImageStorageKey string
	// ImageMaterializationStatus is pending, verifying_legacy, ready, or
	// failed. The verification state fences pre-OCI ext4 references until
	// imaged confirms the canonical artifact still exists.
	ImageMaterializationStatus string
	ImageMaterializationError  string
	ImageMaterializedAt        *time.Time
	// ImageMaterializationAttempts and ImageMaterializationNextAttemptAt
	// are worker-internal retry state. They are intentionally not exposed
	// through the Jobs API; the status/error fields remain the customer
	// contract while transient failures are retried durably.
	ImageMaterializationAttempts      int
	ImageMaterializationNextAttemptAt *time.Time
	// ImageEntrypoint and ImageCmd are the source image's own ENTRYPOINT and
	// CMD, recorded by imaged before it publishes a ready artifact (ADR-1161).
	// ImageConfigRecorded is false for artifacts published before that.
	ImageEntrypoint     []string
	ImageCmd            []string
	ImageConfigRecorded bool
}

// JobScheduleStore is the durable scheduling seam used by schedd. Listing is
// intentionally separate from claiming: each candidate is revalidated and
// advanced in the same transaction that creates its job run, so multiple
// schedulers cannot enqueue duplicate runs and a crash cannot consume a fire
// without persisting the run.
type JobScheduleStore interface {
	JobListScheduled(ctx context.Context) ([]Job, error)
	JobRunCreateScheduled(ctx context.Context, jobID, schedule, timezone string, expectedLastScheduledAt *time.Time, firedAt time.Time) (JobRun, bool, error)
	JobScheduleAdvanceOccurrence(ctx context.Context, jobID, schedule, timezone string, expectedLastScheduledAt *time.Time, firedAt time.Time) (bool, error)
}

// JobScheduleCreateStore is the schedule-aware job admission seam. It keeps
// schedule persistence in the same account-locked transaction as job quota
// admission and row creation.
type JobScheduleCreateStore interface {
	JobCreateScheduledIfUnderQuota(ctx context.Context, job Job, limit int) (Job, error)
}

// JobScheduleUpdateStore atomically updates a job and its schedule. A pointer
// to an empty schedule clears recurring execution; nil leaves the schedule
// untouched. Changing either schedule field resets the occurrence cursor so
// the new rule starts from the update time instead of replaying old fires.
type JobScheduleUpdateStore interface {
	JobUpdateWithSchedule(ctx context.Context, id string, command []string, imageRef *string, ramMB, taskTimeoutSec, maxParallelism, retryMax *int, envOverrides json.RawMessage, status *string, schedule, timezone *string, policyOptions ...JobPolicyOptions) (Job, error)
}

type JobPolicyOptions struct {
	SchedulePolicy *workpolicy.SchedulePolicy
	FailureRules   *workpolicy.FailureRules
}

// JobRegistryCredential is a sealed Basic Auth credential scoped to one job
// image registry. The password is only decrypted by imaged for the duration
// of a pull and is never part of an API response.
type JobRegistryCredential struct {
	ID                string
	AccountID         string
	JobID             string
	Registry          string
	Username          string
	PasswordEncrypted []byte
	CreatedAt         time.Time
	UpdatedAt         time.Time
	LastUsedAt        *time.Time
}

// JobRun is one row of public.job_runs (migrations/00255 + 00574 for
// dead_letter_count). New runs snapshot effective RetryMax, TaskTimeoutS,
// and Command. Legacy rows may retain nil snapshot values. StartedAt and
// FinishedAt stay NULL until the run leaves the queued state. AggregateStatus
// is the closed 6-value vocabulary enforced by job_runs_aggregate_status_check.
type JobRun struct {
	FailureRules         *workpolicy.FailureRules
	OccurrenceID         string
	StartDeadlineAt      *time.Time
	ID                   string
	JobID                string
	AccountID            string
	ExclusiveOperationID string
	ExclusiveGeneration  int64
	TriggerKind          string // 'manual' | 'scheduled' | 'triggered'
	EnvOverrides         json.RawMessage
	Tasks                int
	InputManifestVersion int
	InputDigest          string
	InputManifestURI     string
	InputManifestSHA256  string
	Parallelism          int
	ExecutionClass       string // standard | flexible
	FailurePolicy        string // continue | fail_fast
	EligibleAt           *time.Time
	LatestStartAt        *time.Time
	RetryMax             *int // effective policy; nil only for legacy runs
	TaskTimeoutS         *int // effective policy; nil only for legacy runs
	// Command is the executable and arguments captured when the run was
	// created. Nil denotes a legacy row that predates run snapshots.
	Command []string
	// ProcessUser and ProcessWorkdir override the image's USER and WORKDIR
	// for an image run (ADR-1790); empty keeps the image's own.
	ProcessUser                 string
	ProcessWorkdir              string
	ImageRefSnapshot            string
	ImageResolvedDigestSnapshot string
	ImageStorageKeySnapshot     string
	RAMMBSnapshot               *int
	EffectiveEnvSnapshot        json.RawMessage
	SourceRunID                 *string // linked run when replaying failed inputs
	AggregateStatus             string  // 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled' | 'dead_letter'
	TasksSucceeded              int
	TasksFailed                 int
	TasksCancelled              int
	TasksRunning                int
	DeadLetterCount             int // migrations/00574
	StartedAt                   *time.Time
	FinishedAt                  *time.Time
	CreatedAt                   time.Time
}

// JobRunOptions carries optional execution-time changes. CommandArgs replaces
// the job command's trailing arguments while retaining its executable. A nil
// pointer uses the job's complete command; a pointer to an empty slice runs
// the executable with no trailing arguments.
type JobRunOptions struct {
	FailureRules *workpolicy.FailureRules
	// ID and ownership identify an operation-controlled run. They are only
	// set by the managed operation dispatcher; ordinary JobRun callers leave
	// them empty and receive a generated run ID.
	ID                   string
	ExclusiveOperationID string
	ExclusiveGeneration  int64
	CommandArgs          *[]string
	// RAMMB is an admitted per-run image-run override. Nil snapshots the
	// template's RAM; a value cannot be changed by another concurrent ensure.
	RAMMB *int
	// ExpectedImageStorageKey fences image-run command resolution against
	// a refresh between template lookup and admission.
	ExpectedImageStorageKey string
	// HostedPin is an internal precondition set only after an owner
	// approves a hosted job run. Check it in the run creation transaction.
	HostedPin           *HostedJobRunPin
	Inputs              []JobInput
	InputManifestURI    string
	InputManifestSHA256 string
	ExecutionClass      string
	FailurePolicy       string
	EligibleAt          *time.Time
	LatestStartAt       *time.Time
	// Attach admits the run as an interactive image run (ADR-1330). The
	// session row is written in the run's transaction.
	Attach *JobRunAttach
	// ProcessUser and ProcessWorkdir snapshot an image run's USER and
	// WORKDIR overrides (ADR-1790).
	ProcessUser    string
	ProcessWorkdir string
}

// validateJobRunProcess mirrors the job_runs process CHECKs (ADR-1790) so
// both stores reject the same overrides.
func validateJobRunProcess(opts JobRunOptions) error {
	if opts.RAMMB != nil && api.ValidateJobRAMMB(*opts.RAMMB) != nil {
		return fmt.Errorf("%w: run RAM is invalid", ErrInvalidArgument)
	}
	if len(opts.ProcessUser) > api.ImageRunUserMaxBytes || strings.ContainsRune(opts.ProcessUser, 0) {
		return fmt.Errorf("%w: process user is invalid", ErrInvalidArgument)
	}
	if err := api.ValidateImageRunWorkdir(opts.ProcessWorkdir); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	return nil
}

// JobInput binds an ordered input identity to one task. InputRef is passed to
// the guest as an opaque reference; the customer's image owns retrieval.
type JobInput struct {
	ID  string `json:"input_id"`
	Ref string `json:"input_ref"`
}

func jobInputDigest(inputs []JobInput) (int, string) {
	if len(inputs) == 0 {
		return 0, ""
	}
	encoded, _ := json.Marshal(inputs) // fixed struct fields cannot fail
	return 1, fmt.Sprintf("sha256:%x", sha256.Sum256(encoded))
}

func jobEffectiveEnv(base, overrides json.RawMessage) (json.RawMessage, error) {
	merged := make(map[string]json.RawMessage)
	for _, raw := range []json.RawMessage{base, overrides} {
		if len(raw) == 0 {
			continue
		}
		var entries map[string]json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, fmt.Errorf("state: decode job environment: %w", err)
		}
		for key, value := range entries {
			merged[key] = value
		}
	}
	encoded, err := json.Marshal(merged)
	if err != nil {
		return nil, fmt.Errorf("state: encode job environment: %w", err)
	}
	return encoded, nil
}

// JobTask is one row of public.job_tasks (migrations/00255 + 00571 for
// exit_code + next_attempt_at + relaxed CHECK constraints; 00574 for
// lease_token + lease_expires_at + last_lease_node). The PK is the
// composite (run_id, task_index) so the dispatch-tick SELECT FOR UPDATE
// SKIP LOCKED is index-only on the partial-index hot path.
//
// InstanceID + LeaseToken + LeaseExpiresAt + LastLeaseNode + ErrorClass +
// ErrorMessage + ExitCode + NextAttemptAt + StartedAt + FinishedAt are
// all nullable per schema. The CHECK constraints guarantee the
// relationship between instance_id and status (queued ⇒ NULL;
// claimed ⇒ NOT NULL; terminal ⇒ either, see migrations/00571).
type JobTask struct {
	WorkDecision    *workpolicy.Decision
	OutcomeCode     string
	RunID           string
	TaskIndex       int
	InputID         string // empty for numeric fan-out runs
	InputRef        string // opaque customer reference
	SourceTaskIndex *int   // original index in source run when replayed
	Status          string // 'queued' | 'claimed' | 'succeeded' | 'failed' | 'timeout' | 'cancelled' | 'oom'
	Attempt         int
	InstanceID      *string
	ErrorClass      *string
	ErrorMessage    *string
	ExitCode        *int
	StartedAt       *time.Time
	FinishedAt      *time.Time
	CreatedAt       time.Time
	NextAttemptAt   *time.Time // migrations/00571 — retry backoff gate
	LeaseToken      *string    // migrations/00574
	LeaseExpiresAt  *time.Time // migrations/00574
	LastLeaseNode   *string    // migrations/00574
	LogContent      string     // persisted combined stdout/stderr tail
	LogTruncated    bool       // true when output exceeded the retained tail
	OutputManifest  json.RawMessage
}

// JobTaskAttempt is an immutable outcome for one task attempt. The task row
// remains the current dispatch projection; this record survives later retries.
type JobTaskAttempt struct {
	WorkDecision   *workpolicy.Decision
	OutcomeCode    string
	RunID          string
	TaskIndex      int
	Attempt        int
	InputID        string
	InputRef       string
	Status         string
	InstanceID     *string
	ErrorClass     *string
	ErrorMessage   *string
	ExitCode       *int
	StartedAt      *time.Time
	FinishedAt     time.Time
	LogContent     string
	LogTruncated   bool
	OutputManifest json.RawMessage
}

// --- Quota error ----------------------------------------------------

// JobQuotaScope names the cap that the JobCreate family tripped on.
// Each value corresponds to a JobMaxPerAccount / JobConcurrentPerAccount
// / JobRAMMB / JobTaskTimeoutSec / JobMaxParallelismPerRun /
// JobMaxTasksPerRun / JobMaxRetries slot in pkg/api/limits.go. The
// handler renders scope-specific copy so the customer knows whether
// to delete one of their own jobs (Scope="per_account") or back off
// on a single field (the value-bound scopes).
type JobQuotaScope string

const (
	// JobQuotaScopePerAccount trips when limits.JobMaxPerAccount was
	// reached. Customer-side copy: "delete a job to add another".
	JobQuotaScopePerAccount JobQuotaScope = "per_account"
	// JobQuotaScopeConcurrent trips when limits.JobConcurrentPerAccount
	// was reached — live job_task instances are still running. Copy:
	// "wait for live tasks to finish, or cancel one".
	JobQuotaScopeConcurrent JobQuotaScope = "concurrent"
	// JobQuotaScopeRAMMB trips when limits.JobRAMMB[plan] was exceeded
	// by the requested RAM. Copy: "reduce RAM or upgrade plan".
	JobQuotaScopeRAMMB JobQuotaScope = "ram_mb"
	// JobQuotaScopeTaskTimeout trips when limits.JobTaskTimeoutSec[plan]
	// was exceeded. Copy: "lower the timeout or upgrade plan".
	JobQuotaScopeTaskTimeout JobQuotaScope = "task_timeout"
	// JobQuotaScopeParallelism trips when limits.JobMaxParallelismPerRun
	// was exceeded. Copy: "lower parallelism or upgrade plan".
	JobQuotaScopeParallelism JobQuotaScope = "parallelism_per_run"
	// JobQuotaScopeTasksPerRun trips when limits.JobMaxTasksPerRun was
	// exceeded. Copy: "lower the per-run fan-out or upgrade plan".
	JobQuotaScopeTasksPerRun JobQuotaScope = "tasks_per_run"
	// JobQuotaScopeRetries trips when limits.JobMaxRetries was exceeded.
	// Copy: "lower retry_max or upgrade plan".
	JobQuotaScopeRetries JobQuotaScope = "retries"
)

// JobQuotaError is returned by the JobCreate / JobRunCreate paths when
// a per-plan cap is reached. Distinct from CronQuotaError so errors.As
// recovers Scope / Limit / Observed for the apid handler's render path,
// and so errors.Is(err, ErrJobQuotaExceeded) doesn't collide with the
// cron chain.
type JobQuotaError struct {
	Scope    JobQuotaScope
	Limit    int
	Observed int
}

func (e *JobQuotaError) Error() string {
	return fmt.Sprintf("state: job quota exceeded (scope=%s, limit=%d, observed=%d)", e.Scope, e.Limit, e.Observed)
}

// Is allows errors.Is(err, ErrJobQuotaExceeded) to match any *JobQuotaError.
func (e *JobQuotaError) Is(target error) bool {
	return target == ErrJobQuotaExceeded
}

// ErrJobQuotaExceeded is the sentinel callers compare against via errors.Is.
// apid's createJob + createJobRun handlers branch on errors.As to read
// the typed fields; the per-scope render copy in pkg/api/errors.go
// (ErrJobQuota) consumes Scope / Limit / Observed.
var ErrJobQuotaExceeded = errors.New("state: job quota exceeded")

// jobLiveConcurrencyCap applies the production dispatch fallback for a Free
// or malformed plan row. Free cannot create jobs through the API, but an old
// queued row must not bypass the Hobby floor by indexing a zero cap.
func jobLiveConcurrencyCap(plan api.Plan) int {
	if !plan.Valid() || plan == api.PlanFree {
		plan = api.PlanHobby
	}
	return api.JobConcurrentPerAccount[plan.PlanIndex()]
}

// JobQuotaCreator is the optional atomic job-template admission seam. The
// caller supplies the already-resolved plan cap; implementations serialize
// the count and insert so concurrent POST /v1/jobs requests cannot overshoot
// JobMaxPerAccount. It is optional on JobStore for compatibility with small
// test doubles that only need the basic CRUD methods.
type JobQuotaCreator interface {
	JobCreateIfUnderQuota(ctx context.Context, accountID, name, kind, imageRef string, command []string, ramMB, taskTimeoutSec, maxParallelism, retryMax int, envOverrides json.RawMessage, limit int) (Job, error)
}

// JobImageMaterializationStore is the narrow persistence seam used by imaged
// to publish the resolved OCI digest and ext4 storage key. It stays
// optional so small Store test doubles do not need to implement the worker
// queue surface.
type JobImageMaterializationStore interface {
	JobListPendingImageMaterialization(ctx context.Context, limit int) ([]Job, error)
	JobSetImageMaterialization(ctx context.Context, id, sourceRef, status, resolvedDigest, storageKey, failure string) (Job, error)
}

// JobImageMaterializationClaimer is the optional durable worker queue seam.
// Implementations claim pending rows with a lease so multiple imaged nodes do
// not build the same artifact concurrently, and record failures with a
// bounded retry schedule. It is separate from JobImageMaterializationStore
// so narrow test doubles can keep the original publication-only surface.
type JobImageMaterializationClaimer interface {
	JobClaimImageMaterialization(ctx context.Context, id, owner string, lease time.Duration) (Job, error)
	JobClaimPendingImageMaterialization(ctx context.Context, limit int, owner string, lease time.Duration) ([]Job, error)
	JobRecordImageMaterializationFailure(ctx context.Context, id, sourceRef, owner, reason string, retryAt time.Time, maxAttempts int) (Job, error)
}

// JobImageMaterializationLeaseRenewer extends only a live claim; expired or
// superseded workers cannot resurrect their lease.
type JobImageMaterializationLeaseRenewer interface {
	JobRenewImageMaterializationLease(ctx context.Context, id, sourceRef, owner string, attempt int, lease time.Duration) error
}

// JobImageMaterializationPublisher is the claim-fenced success path for an
// imaged worker. The attempt and owner must still match a live claim when the
// immutable artifact key is published; a worker that lost its lease must not
// replace a newer worker's artifact.
type JobImageMaterializationPublisher interface {
	JobPublishImageMaterialization(ctx context.Context, id, sourceRef, owner string, attempt int, resolvedDigest, storageKey string) (Job, error)
}

// JobLegacyArtifactVerificationStore is a separate lease queue for old
// apps/...ext4 references. Older imaged binaries only claim status=pending,
// so migration can move falsely-ready legacy rows here before the new worker
// starts without letting the old OCI parser consume them during a rollout.
// A present legacy object must be copied to promotedKey (the job-owned
// jobs/<id>.ext4 key) before the row can become ready: app layers have a
// shorter GC lifetime than jobs.
type JobLegacyArtifactVerificationStore interface {
	JobClaimLegacyArtifactVerification(ctx context.Context, limit int, owner string, lease time.Duration) ([]Job, error)
	JobFinishLegacyArtifactVerification(ctx context.Context, id, sourceRef, owner, promotedKey string, found bool, reason string) (Job, error)
	JobRetryLegacyArtifactVerification(ctx context.Context, id, sourceRef, owner, reason string, retryAt time.Time) (Job, error)
}

// JobRegistryCredentialStore is the optional persistence seam for private OCI
// credentials used by job image materialization. It is separate from the
// app-scoped registry credential surface because jobs are account-owned and do
// not have an app parent.
type JobRegistryCredentialStore interface {
	UpsertJobRegistryCredential(ctx context.Context, accountID, jobID, registry, username string, passwordEncrypted []byte) error
	GetJobRegistryCredential(ctx context.Context, accountID, jobID, registry string) (JobRegistryCredential, error)
	ListJobRegistryCredentials(ctx context.Context, accountID, jobID string) ([]JobRegistryCredential, error)
	DeleteJobRegistryCredential(ctx context.Context, accountID, jobID, registry string) error
	JobRegistryCredentialQuotaCheck(ctx context.Context, accountID, jobID, registry string) (count int, exists bool, err error)
	MarkJobRegistryCredentialUsed(ctx context.Context, accountID, jobID, registry string) error
}

// newUUIDString is a thin shim over uuid.NewString so the memstore
// can mint row ids without pulling in a context argument. The pgstore
// path uses gen_random_uuid() at the SQL boundary, so this helper is
// memstore-only.
func newUUIDString() string {
	return uuid.NewString()
}

// --- JobStore sub-interface -----------------------------------------

// JobStore is the persistence surface for the jobs / job_runs / job_tasks
// tables. It is a sub-interface embedded into Store so the JobStore-
// specific test doubles don't have to satisfy the whole Store surface,
// matching the ComputeNodeUsageBatcher precedent (store.go:582). The
// full ownership rationale:
//
//   - apid owns JobCreate / JobGetByID / JobGetByName / JobListByAccount /
//     JobUpdate / JobSoftDelete / JobRunListByJob / JobRunListByAccount /
//     JobTaskList / JobTaskGet (customer CRUD + read-back).
//   - schedd owns JobRunCreate / JobRunGetByID / JobRunRecompute /
//     JobRunCancel / JobRunIncrementDeadLetter / JobTaskClaimBatch /
//     JobTaskMarkClaimed / JobTaskMarkTerminal / JobTaskRetry /
//     JobTaskCancel (dispatch tick + lifecycle transitions).
//   - the reaper goroutine inside schedd owns JobTaskFindStuck +
//     JobTaskRetry (reclaim expired leases).
//   - apid's admission-control gate (and meterd's billing sweep) own
//     JobCountByAccount + JobConcurrentByAccount.
//
// Failure modes are noted per method. The optional JobQuotaCreator follows
// the cron pgstore precedent: SELECT FOR UPDATE on the parent row serialises
// count-then-insert, transaction-scoped so the count read and insert are
// atomic. The primitive JobCountByAccount remains available for read paths.
type JobStore interface {
	// --- jobs (template) ---

	// JobCreate inserts a new job row. accountID is the owning tenant.
	// name is the customer-facing slug (CHECK constraints on length +
	// charset, see migrations/00255 jobs_name_check). command is the
	// OCI entrypoint (migrations/00572, capped at 64 entries).
	// ramMB / taskTimeoutSec / maxParallelism / retryMax are clamped
	// against the per-plan caps by the caller (apid) before this is
	// invoked — this method does NOT enforce plan caps. envOverrides
	// is the open-vocabulary jsonb map.
	//
	// Failure modes:
	//   - ErrConflict on duplicate (account_id, name) while the row
	//     is non-deleted (jobs_account_name_uniq partial index).
	//   - mapErr-wrapped CHECK violations if the caller violated
	//     the schema constraints (handler validation prevents this).
	//   - mapErr-wrapped FK violations if accountID does not resolve.
	JobCreate(ctx context.Context, accountID, name, kind, imageRef string, command []string, ramMB, taskTimeoutSec, maxParallelism, retryMax int, envOverrides json.RawMessage) (Job, error)
	// JobGetByID returns ErrNotFound when the row is missing OR when
	// it is in status='deleted' (soft-tombstoned jobs are invisible
	// to customer CRUD — they show up only in admin audit paths).
	JobGetByID(ctx context.Context, id string) (Job, error)
	// JobGetByName mirrors JobGetByID by the customer-facing slug.
	// Same ErrNotFound semantics; the partial unique index
	// jobs_account_name_uniq (WHERE status<>'deleted') means the
	// soft-tombstone is invisible to this lookup.
	JobGetByName(ctx context.Context, accountID, name string) (Job, error)
	// JobListByAccount paginates the dashboard's primary index
	// (jobs_account_idx: (account_id, created_at DESC)). limit /
	// offset are passed verbatim to LIMIT/OFFSET — handler validates
	// the bounds (limit > 0, limit <= 200, offset >= 0).
	JobListByAccount(ctx context.Context, accountID string, limit, offset int) ([]Job, error)
	// JobUpdate mutates the optional fields of a job row. nil
	// pointers leave the column untouched. status='deleted' is the
	// soft-delete path — JobSoftDelete is the customer-facing
	// variant that enforces the no-live-instances guard via the
	// soft_delete_job_if_no_live_instances() helper.
	//
	// Failure modes:
	//   - ErrNotFound on missing row.
	//   - ErrConflict while any task from an existing run is queued or claimed.
	//   - mapErr-wrapped CHECK violations if any of the values
	//     violate the schema constraint.
	JobUpdate(ctx context.Context, id string, command []string, imageRef *string, ramMB, taskTimeoutSec, maxParallelism, retryMax *int, envOverrides json.RawMessage, status *string) (Job, error)
	// JobSoftDelete flips status='active'|'paused' to status='deleted'
	// iff no queued/claimed job task or live job_task instance exists
	// for the job. Implemented via the soft_delete_job_if_no_live_instances()
	// PL/pgSQL helper (migrations/00576) on PgStore; memstore mirrors
	// the predicate directly.
	//
	// Returned tuple:
	//   - deleted=true,  hasLiveInstances=false: row flipped.
	//   - deleted=false, hasLiveInstances=true:  row stayed active;
	//                                            caller maps to
	//                                            CodeJobHasLiveInstances.
	//   - deleted=false, hasLiveInstances=false: row already deleted
	//                                            (idempotent — soft-
	//                                            delete of an already-
	//                                            soft-deleted job is
	//                                            a no-op success).
	//   - error: ErrNotFound when the id does not resolve.
	JobSoftDelete(ctx context.Context, id string) (deleted bool, hasLiveInstances bool, err error)
	// JobCountByAccount counts the non-deleted jobs on the account
	// (the jobs_account_idx covers this read path). Used by the
	// apid admission-control gate to enforce JobMaxPerAccount.
	JobCountByAccount(ctx context.Context, accountID string) (int, error)
	// JobConcurrentByAccount counts the live job_task instances on
	// the account (instances.kind='job_task' AND state IN
	// ('waking','cold_booting','running')). Dispatch uses this read as a
	// fast path; CreateAndClaimJobInstance enforces the cap atomically.
	JobConcurrentByAccount(ctx context.Context, accountID string) (int, error)

	// --- job_runs ---

	// JobRunCreate inserts a job_runs row + fans out `tasks` rows
	// in job_tasks, all inside one transaction. The fan-out uses
	// generate_series so a 5000-task run is one INSERT, not 5000.
	// parallelism / retryMaxOverride / taskTimeoutOverride are the
	// per-run fields; nil pointers capture the parent job's current values.
	//
	// Returns the run row + the fanned-out task slice (task_index 0..N-1,
	// all status='queued') so the caller can echo them back without
	// a second round-trip.
	//
	// Failure modes:
	//   - ErrNotFound when the parent job_id is gone (FK violation).
	//   - mapErr-wrapped CHECK violations on bad tasks / parallelism.
	JobRunCreate(ctx context.Context, jobID, accountID, triggerKind string, parallelism, retryMaxOverride, taskTimeoutOverride *int, envOverrides json.RawMessage, tasks int, options ...JobRunOptions) (JobRun, []JobTask, error)
	// JobRunReplayFailed creates a linked run from the source run's failed,
	// timed-out, OOM, and cancelled task inputs. Source must be terminal.
	JobRunReplayFailed(ctx context.Context, sourceRunID, accountID string) (JobRun, []JobTask, error)
	// JobRunGetByID returns ErrNotFound when the row is missing.
	// Does NOT cascade through tasks — callers that need the task
	// slice call JobTaskList separately so the read paths stay
	// independently cacheable.
	JobRunGetByID(ctx context.Context, id string) (JobRun, error)
	// JobRunListByExclusiveOperation returns the durable incarnations owned by
	// an operation. A replacement generation cancels older runs before it is
	// dispatched, while task commits remain generation-fenced in storage.
	JobRunListByExclusiveOperation(ctx context.Context, accountID, operationID string) ([]JobRun, error)
	// JobRunListByJob paginates the per-job run list
	// (job_runs_job_idx: (job_id, created_at DESC)). Used by the
	// job-detail page on the dashboard.
	JobRunListByJob(ctx context.Context, jobID string, limit, offset int) ([]JobRun, error)
	// JobRunListByAccount paginates the per-account run list
	// (job_runs_account_idx). Used by the dashboard's runs tab.
	JobRunListByAccount(ctx context.Context, accountID string, limit, offset int) ([]JobRun, error)
	// JobRunListActive returns only queued/running runs, newest first.
	// accountID optionally narrows the operator incident query to one tenant;
	// an empty value provides the bounded fleet view needed to locate capacity
	// consumers without an unbounded application-side scan.
	JobRunListActive(ctx context.Context, accountID string, limit, offset int) ([]JobRun, error)
	// JobRunRecompute recomputes the denormalised counter columns
	// (tasks_succeeded / tasks_failed / tasks_cancelled / tasks_running
	// / dead_letter_count) + the aggregate_status in a single SQL.
	// Called by schedd after every task lifecycle transition.
	//
	// Returns the refreshed run row so the caller can echo it back
	// to the API client without a follow-up JobRunGetByID.
	//
	// Failure modes:
	//   - ErrNotFound when the run id is missing (e.g. the run was
	//     hard-deleted between ClaimBatch and recompute).
	JobRunRecompute(ctx context.Context, runID string) (JobRun, error)
	// JobTaskExpireUnstarted cancels up to 1000 queued flexible tasks whose
	// latest-start time passed. The scheduler recomputes returned runs.
	JobTaskExpireUnstarted(ctx context.Context, now time.Time) ([]string, error)
	// JobRunCancel transitions every non-terminal task of the run
	// to status='cancelled' and flips the run's aggregate_status to
	// 'cancelled' (or stays 'cancelled' if it was already terminal-
	// cancelled). Idempotent: a re-call on a cancelled run is a
	// no-op success.
	//
	// Returns the refreshed run row.
	JobRunCancel(ctx context.Context, runID string) (JobRun, error)
	// JobRunIncrementDeadLetter bumps dead_letter_count by 1. Called
	// by schedd when a task exhausts retry_max and the dispatcher
	// writes a dead-letter envelope (the run-level dead_letter
	// counter rolls up the per-task dead-letter decisions).
	//
	// Failure modes:
	//   - ErrNotFound on missing run id.
	JobRunIncrementDeadLetter(ctx context.Context, runID string) error
	// JobRunReopenDeadLetter removes one exhausted-task marker after an
	// explicit task retry and reopens the run's terminal timestamps.
	JobRunReopenDeadLetter(ctx context.Context, runID string) error

	// --- job_tasks ---

	// JobTaskClaimBatch returns up to `limit` queued candidates ordered by
	// created_at ASC. The selection lock ends with this method's transaction;
	// CreateAndClaimJobInstance is the authoritative queued->claimed race and
	// atomically rolls back a losing instance insert.
	//
	// Failure modes:
	//   - mapErr-wrapped SQL errors on tx begin / commit.
	JobTaskClaimBatch(ctx context.Context, limit int) ([]JobTask, error)
	// JobTaskMarkClaimed transitions a single task from queued to
	// claimed AND stamps the lease columns (lease_token, lease_expires_at,
	// last_lease_node). Called by schedd after WakeJob mints the
	// microVM instance.
	//
	// Returns ErrNotFound when (run_id, task_index) does not resolve
	// OR when the task is no longer status='queued' (e.g. a parallel
	// dispatcher claimed it first; lost the race).
	JobTaskMarkClaimed(ctx context.Context, runID string, taskIndex int, instanceID, leaseToken string, leaseExpiresAt time.Time, nodeID string) error
	// CreateAndClaimJobInstance atomically checks account live concurrency and
	// run parallelism, creates the job-task instance row, and attaches it to a
	// still-queued task. A rejected claim leaves no unowned job VM row behind.
	CreateAndClaimJobInstance(ctx context.Context, instanceID, jobID, runID string, taskIndex int, instanceState string, ramMB int, computeNodeID, wakeID, leaseToken string, leaseExpiresAt time.Time, leaseOwnerNodeID string) (Instance, error)
	// JobTaskMarkTerminal transitions a single task to a terminal
	// status ('succeeded' | 'failed' | 'timeout' | 'cancelled' |
	// 'oom') AND stamps exit_code + error_class + error_message +
	// finished_at. Called by schedd when the guest's job-exit stream
	// arrives, or by the reaper when a lease expires.
	//
	// Returns ErrNotFound when (run_id, task_index) does not resolve
	// OR when the task is already terminal (the WHERE clause gates
	// on status IN ('queued','claimed')).
	JobTaskMarkTerminal(ctx context.Context, runID string, taskIndex int, status string, exitCode int, errorClass, errorMessage string, finishedAt time.Time) error
	// JobTaskMarkTerminalWithLogs atomically persists the retained combined
	// stdout/stderr tail while settling a guest-reported terminal task. Keeping
	// both writes in one transaction prevents cleanup from destroying the only
	// copy of successful job output before it is durable.
	JobTaskMarkTerminalWithLogs(ctx context.Context, runID string, taskIndex int, status string, exitCode int, errorClass, errorMessage, logContent string, logTruncated bool, finishedAt time.Time) error
	// JobTaskCompleteClaimedWithLogs is the guest-exit variant: it only
	// accepts the currently claimed instance and lease. This prevents a
	// delayed exit from settling a task that was already retried or cancelled.
	JobTaskCompleteClaimedWithLogs(ctx context.Context, runID string, taskIndex int, instanceID, leaseToken, status string, exitCode int, errorClass, errorMessage, logContent string, logTruncated bool, finishedAt time.Time, outputManifest ...json.RawMessage) error
	// JobTaskRetry reverses a failed/timeout/oom/cancelled transition back to
	// queued and stamps next_attempt_at with the per-attempt backoff
	// (JobBackoffBaseSeconds * 2^(attempt-1), capped at
	// JobBackoffMaxSeconds — caller computes the timestamp). The
	// task's attempt counter is incremented and the prior instance_id
	// is cleared so the next dispatch mints a fresh microVM.
	//
	// Returns ErrNotFound when (run_id, task_index) does not resolve.
	JobTaskRetry(ctx context.Context, runID string, taskIndex int, nextAttemptAt time.Time) error
	// JobTaskFailBoot settles a claimed task whose VM did not boot. The
	// instance ID and lease token fence a late failure from a newer attempt
	// or a concurrent exit/cancellation. A retry consumes one attempt and
	// respects nextAttemptAt; an exhausted task becomes a terminal failure
	// with a customer-visible infrastructure error. Returns ErrNotFound if
	// the claim no longer belongs to this boot.
	JobTaskFailBoot(ctx context.Context, runID string, taskIndex int, instanceID, leaseToken string, retryMax int, nextAttemptAt time.Time, errorMessage string) (retryScheduled bool, err error)
	// JobTaskRequeue reverses a CLAIMED-but-not-yet-executed task
	// back to 'queued' WITHOUT incrementing the attempt counter.
	// Used by the dispatch tick when admission / quota fails before
	// the customer's code runs (CR-7 /
	// code-review #7 — the previous code path called JobTaskRetry
	// for transient rejections, which silently consumed the
	// customer's retry budget for failures that were never the
	// customer's fault). Stamps next_attempt_at so the next
	// dispatch tick picks the task up; clears instance_id +
	// lease_token + lease_expires_at + last_lease_node + started_at
	// so the next claim mints a fresh microVM.
	//
	// Distinct from JobTaskRetry's contract in two ways: attempt is
	// NOT incremented, and the WHERE clause accepts both 'queued'
	// and 'claimed' (JobTaskRetry only matches rows that previously
	// reached a terminal state).
	//
	// Returns ErrNotFound when (run_id, task_index) does not resolve.
	JobTaskRequeue(ctx context.Context, runID string, taskIndex int, nextAttemptAt time.Time) error
	// JobTaskDeferQueued postpones an eligible queued task without touching its
	// lease or attempt. The expected attempt and due-time predicate fence a
	// concurrent claim or a newer boot-failure retry. ErrNotFound means this
	// candidate is no longer eligible; dispatch may continue safely.
	JobTaskDeferQueued(ctx context.Context, runID string, taskIndex, expectedAttempt int, nextAttemptAt time.Time) error
	// JobTaskCancel transitions a single task to status='cancelled'
	// (called when the parent run is cancelled mid-flight, or when
	// the job is paused). Idempotent on tasks already terminal.
	//
	// Returns ErrNotFound when (run_id, task_index) does not resolve.
	JobTaskCancel(ctx context.Context, runID string, taskIndex int) error
	// JobTaskFindStuck returns claimed tasks whose lease_expires_at
	// is older than now()-ttl (lease expired; the owning schedd
	// crashed / lost connectivity). The reaper loops over this set
	// and calls JobTaskRetry (or JobTaskMarkTerminal if attempt has
	// exhausted retry_max) per row.
	JobTaskFindStuck(ctx context.Context, ttl time.Duration) ([]JobTask, error)
	// JobTaskReapClaimed fences a stale lease by token and expiry, then
	// atomically retries or times out the task and accounts for dead letter.
	// ErrNotFound means the lease was renewed or another owner settled it.
	JobTaskReapClaimed(ctx context.Context, runID string, taskIndex int, leaseToken string, cutoff time.Time, retryMax int, nextAttemptAt time.Time) (retryScheduled bool, err error)
	// JobTaskGet returns ErrNotFound when (run_id, task_index) does
	// not resolve.
	JobTaskGet(ctx context.Context, runID string, taskIndex int) (JobTask, error)
	// JobTaskList paginates the per-run task slice
	// (job_tasks_run_idx: (run_id, task_index)). Used by the
	// run-detail page on the dashboard.
	JobTaskList(ctx context.Context, runID string, limit, offset int) ([]JobTask, error)
	// JobTaskAttemptList returns completed attempts in attempt order. Records
	// remain available after the task projection is reset for a retry.
	JobTaskAttemptList(ctx context.Context, runID string, taskIndex, limit, offset int) ([]JobTaskAttempt, error)
	// ListJobInstances (issue #1184 Workstream A / ADR-099) returns
	// every live kind='job_task' instance for the meterd
	// sampler. Mirrors ListAllApps for the job workload class:
	// only rows with state IN ('waking','cold_booting','running') are
	// included; terminal rows remain available through the normal
	// instance retention path.
	ListJobInstances(ctx context.Context) ([]Instance, error)
	// ListOrphanedJobInstances returns live job-task instances that are not
	// owned by the matching claimed task. It includes both terminal-task VMs
	// whose first destroy failed and unbound rows left by older schedulers.
	ListOrphanedJobInstances(ctx context.Context, limit int) ([]Instance, error)
}

// compile-time check: api.Limits is referenced (the JobQuotaError
// payload uses its shape indirectly) so an accidental deletion of the
// Limits type would surface here.
var _ = api.Limits{}

// NodeScopedJobTaskClaimer is JobTaskClaimBatch without the tasks of managed
// jobs whose app another node owns. Such a job carries its app's secrets, and
// secretd takes a peer's grant only from the app's owner node
// (ADR-20261110210000), so that node's schedd dispatches it. Jobs of no app
// and of unowned apps stay claimable by every node; an empty nodeID claims
// any job.
type NodeScopedJobTaskClaimer interface {
	JobTaskClaimBatchForNode(ctx context.Context, nodeID string, limit int) ([]JobTask, error)
}
