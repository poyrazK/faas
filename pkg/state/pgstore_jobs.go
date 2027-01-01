// pgstore_jobs.go is the ADR-099 / issue #1184 Workstream A Postgres
// adapter for the JobStore sub-interface (defined in jobs.go). Mirrors
// the cron pgstore style: raw SQL via s.pool.QueryRow / Query /
// BeginTx, mapErr at the boundary, errors wrapped with %w + operation
// context per the package-wide CLAUDE.md convention.
//
// Each method's docstring names the failure modes (ErrNotFound, ErrConflict,
// *JobQuotaError, mapErr-wrapped SQL errors) and the lock semantics (the
// few methods that hold a transaction-scoped row lock call it out
// explicitly).
//
// Column-order contract: scanJobTaskCols / scanJobRunCols / scanJobCols
// are the single source of column order for SELECTs against
// job_tasks / job_runs / jobs respectively. Every SELECT lists the
// columns in the order the helper expects; if a future column lands,
// update both the helper and every SELECT in the same commit so a
// SELECT-write drift cannot silently swallow a column.
package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/jobresult"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// --- column-order contracts ----------------------------------------

// jobSelectCols is the canonical column order for jobs. Keep in lock-
// step with scanJobCols and the migrations 00255 + 00572 DDL. The
// command column (00572) is the last entry so the SELECT list reads
// in schema-add order; image materialization columns follow it.
const jobSelectCols = `id, account_id, kind, name, image_ref, ram_mb, task_timeout_s,
       max_parallelism, retry_max, env_overrides, status, created_at,
       updated_at, command, coalesce(image_resolved_digest, ''),
       coalesce(image_storage_key, ''), image_materialization_status,
       coalesce(image_materialization_error, ''),
       image_materialized_at, image_materialization_attempts,
       image_materialization_next_attempt_at, coalesce(cron_schedule, ''),
       cron_timezone, last_scheduled_at, schedule_policy, failure_rules, schedule_revision,
       coalesce(image_entrypoint, '{}'), coalesce(image_cmd, '{}'), image_entrypoint is not null,
       coalesce(environment_git_source_id::text, '')`

// jobRunSelectCols is the canonical column order for job_runs.
// Includes dead_letter_count (00574). ORDER BY id keeps the contract
// stable when the dashboard adds new columns.
const jobRunSelectCols = `id, job_id, account_id, trigger_kind, env_overrides, tasks,
       parallelism, retry_max, task_timeout_s, aggregate_status,
       tasks_succeeded, tasks_failed, tasks_cancelled, tasks_running,
       dead_letter_count, started_at, finished_at, created_at, command,
       execution_class, eligible_at, latest_start_at, failure_policy,
       input_manifest_version, coalesce(input_digest, ''),
       coalesce(image_ref_snapshot, ''), coalesce(image_resolved_digest_snapshot, ''),
       coalesce(image_storage_key_snapshot, ''), ram_mb_snapshot,
       effective_env_snapshot, source_run_id,
       coalesce(input_manifest_uri, ''), coalesce(input_manifest_sha256, ''), failure_rules, coalesce(occurrence_id::text, ''), start_deadline_at,
       coalesce(exclusive_operation_id::text, ''), coalesce(exclusive_generation, 0),
       coalesce(process_user, ''), coalesce(process_workdir, '')`

// jobTaskSelectCols is the canonical column order for job_tasks.
// Includes exit_code + next_attempt_at (00571), lease_token +
// lease_expires_at + last_lease_node (00574). The dispatch-tick
// SELECT FOR UPDATE SKIP LOCKED in JobTaskClaimBatch uses this list
// too — same row surface, same scan helper.
const jobTaskSelectCols = `run_id, task_index, status, attempt, instance_id, error_class,
       error_message, exit_code, started_at, finished_at, created_at,
       next_attempt_at, lease_token, lease_expires_at, last_lease_node,
	       log_content, log_truncated, coalesce(input_id, ''), coalesce(input_ref, ''),
	       output_manifest, source_task_index, work_decision, outcome_code`

// jobTaskSelectColsQualified is the same column order as jobTaskSelectCols,
// with an explicit table qualifier for joins that also expose a status column.
const jobTaskSelectColsQualified = `job_tasks.run_id, job_tasks.task_index,
       job_tasks.status, job_tasks.attempt, job_tasks.instance_id,
       job_tasks.error_class, job_tasks.error_message, job_tasks.exit_code,
       job_tasks.started_at, job_tasks.finished_at, job_tasks.created_at,
       job_tasks.next_attempt_at, job_tasks.lease_token,
       job_tasks.lease_expires_at, job_tasks.last_lease_node,
       job_tasks.log_content, job_tasks.log_truncated,
	       coalesce(job_tasks.input_id, ''), coalesce(job_tasks.input_ref, ''),
	       job_tasks.output_manifest, job_tasks.source_task_index, job_tasks.work_decision, job_tasks.outcome_code`

// scanJobCols reads the jobSelectCols row into a Job. Nullable columns
// don't apply (every column on jobs is NOT NULL), but env_overrides
// is jsonb — pgx decodes it into json.RawMessage directly via Scan.
func scanJobCols(scan func(...any) error) (Job, error) {
	var j Job
	var envOverrides []byte
	if err := scan(&j.ID, &j.AccountID, &j.Kind, &j.Name, &j.ImageRef, &j.RAMMB,
		&j.TaskTimeoutS, &j.MaxParallelism, &j.RetryMax, &envOverrides, &j.Status,
		&j.CreatedAt, &j.UpdatedAt, &j.Command, &j.ImageResolvedDigest,
		&j.ImageStorageKey, &j.ImageMaterializationStatus,
		&j.ImageMaterializationError, &j.ImageMaterializedAt,
		&j.ImageMaterializationAttempts, &j.ImageMaterializationNextAttemptAt,
		&j.CronSchedule, &j.CronTimezone, &j.LastScheduledAt, &j.SchedulePolicy, &j.FailureRules, &j.ScheduleRevision,
		&j.ImageEntrypoint, &j.ImageCmd, &j.ImageConfigRecorded, &j.EnvironmentGitSourceID); err != nil {
		return Job{}, err
	}
	if len(envOverrides) > 0 {
		j.EnvOverrides = json.RawMessage(envOverrides)
	}
	return j, nil
}

// scanJobRunCols reads the jobRunSelectCols row into a JobRun.
// Nullable columns (retry_max, task_timeout_s, started_at, finished_at)
// scan into *int / *time.Time so the distinction between "unset" and
// "zero" is preserved.
func scanJobRunCols(scan func(...any) error) (JobRun, error) {
	var r JobRun
	var envOverrides, effectiveEnv []byte
	if err := scan(&r.ID, &r.JobID, &r.AccountID, &r.TriggerKind, &envOverrides,
		&r.Tasks, &r.Parallelism, &r.RetryMax, &r.TaskTimeoutS, &r.AggregateStatus,
		&r.TasksSucceeded, &r.TasksFailed, &r.TasksCancelled, &r.TasksRunning,
		&r.DeadLetterCount, &r.StartedAt, &r.FinishedAt, &r.CreatedAt,
		&r.Command, &r.ExecutionClass, &r.EligibleAt, &r.LatestStartAt,
		&r.FailurePolicy, &r.InputManifestVersion, &r.InputDigest,
		&r.ImageRefSnapshot, &r.ImageResolvedDigestSnapshot,
		&r.ImageStorageKeySnapshot, &r.RAMMBSnapshot, &effectiveEnv,
		&r.SourceRunID, &r.InputManifestURI, &r.InputManifestSHA256, &r.FailureRules, &r.OccurrenceID, &r.StartDeadlineAt,
		&r.ExclusiveOperationID, &r.ExclusiveGeneration, &r.ProcessUser, &r.ProcessWorkdir); err != nil {
		return JobRun{}, err
	}
	if len(envOverrides) > 0 {
		r.EnvOverrides = json.RawMessage(envOverrides)
	}
	r.EffectiveEnvSnapshot = append(json.RawMessage(nil), effectiveEnv...)
	return r, nil
}

// scanJobTaskCols reads the jobTaskSelectCols row into a JobTask.
// Every nullable column scans into its *T type so the JobTask surface
// is pointer-clean — caller code never has to deal with sql.Null*.
func scanJobTaskCols(scan func(...any) error) (JobTask, error) {
	var t JobTask
	var outputManifest []byte
	if err := scan(&t.RunID, &t.TaskIndex, &t.Status, &t.Attempt, &t.InstanceID,
		&t.ErrorClass, &t.ErrorMessage, &t.ExitCode, &t.StartedAt, &t.FinishedAt,
		&t.CreatedAt, &t.NextAttemptAt, &t.LeaseToken, &t.LeaseExpiresAt,
		&t.LastLeaseNode, &t.LogContent, &t.LogTruncated,
		&t.InputID, &t.InputRef, &outputManifest, &t.SourceTaskIndex, &t.WorkDecision, &t.OutcomeCode); err != nil {
		return JobTask{}, err
	}
	t.OutputManifest = json.RawMessage(outputManifest)
	return t, nil
}

// scanJob wraps scanJobCols and maps pgx.ErrNoRows to ErrNotFound.
func scanJob(row pgx.Row) (Job, error) {
	j, err := scanJobCols(row.Scan)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Job{}, ErrNotFound
		}
		return Job{}, err
	}
	return j, nil
}

// scanJobRun wraps scanJobRunCols and maps pgx.ErrNoRows to ErrNotFound.
func scanJobRun(row pgx.Row) (JobRun, error) {
	r, err := scanJobRunCols(row.Scan)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return JobRun{}, ErrNotFound
		}
		return JobRun{}, err
	}
	return r, nil
}

type pgxQueryRower interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// scanJobTask wraps scanJobTaskCols and maps pgx.ErrNoRows to ErrNotFound.
func scanJobTask(row pgx.Row) (JobTask, error) {
	t, err := scanJobTaskCols(row.Scan)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return JobTask{}, ErrNotFound
		}
		return JobTask{}, err
	}
	return t, nil
}

func scanJobs(rows pgx.Rows) ([]Job, error) {
	var out []Job
	for rows.Next() {
		j, err := scanJobCols(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func scanJobRuns(rows pgx.Rows) ([]JobRun, error) {
	var out []JobRun
	for rows.Next() {
		r, err := scanJobRunCols(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func scanJobTasks(rows pgx.Rows) ([]JobTask, error) {
	var out []JobTask
	for rows.Next() {
		t, err := scanJobTaskCols(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// --- jobs (template) ------------------------------------------------

// JobCreate inserts a new job row. The id defaults to gen_random_uuid()
// at the SQL boundary, so the caller doesn't have to mint one. The
// env_overrides parameter is json.RawMessage — pgx writes it verbatim
// as jsonb, so a nil payload serialises as NULL (the column is NOT
// NULL with DEFAULT '{}'::jsonb, so we coerce nil to '{}' to keep the
// CHECK happy).
//
// Returns the inserted row via RETURNING *. Failure modes:
//   - ErrConflict on duplicate (account_id, name) while the row is
//     non-deleted (jobs_account_name_uniq partial index).
//   - mapErr-wrapped FK violations if accountID does not resolve.
//   - mapErr-wrapped CHECK violations if the caller violated schema
//     constraints (handler validation prevents this in production).
func (s *PgStore) JobCreate(ctx context.Context, accountID, name, kind, imageRef string, command []string, ramMB, taskTimeoutSec, maxParallelism, retryMax int, envOverrides json.RawMessage) (Job, error) {
	if len(envOverrides) == 0 {
		envOverrides = json.RawMessage("{}")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Job{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := financialComputeJobCreationAllowed(ctx, tx, accountID); err != nil {
		return Job{}, err
	}
	row := tx.QueryRow(ctx,
		`insert into jobs (account_id, kind, name, image_ref, ram_mb,
		                  task_timeout_s, max_parallelism, retry_max,
		                  env_overrides, command)
		 values ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10)
		 returning `+jobSelectCols,
		accountID, kind, name, imageRef, ramMB, taskTimeoutSec, maxParallelism, retryMax, []byte(envOverrides), nonNilArgs(command))
	created, err := scanJob(row)
	if err != nil {
		return Job{}, err
	}
	return created, tx.Commit(ctx)
}

// JobGetByID returns ErrNotFound when the row is missing OR when it
// is in status='deleted' (soft-tombstoned jobs are invisible to
// customer CRUD — the dashboard's admin audit path is a separate
// surface that bypasses this gate).
func (s *PgStore) JobGetByID(ctx context.Context, id string) (Job, error) {
	return s.jobByID(ctx, id, false)
}

func (s *PgStore) jobByID(ctx context.Context, id string, imageRunHistory bool) (Job, error) {
	return jobByIDWith(ctx, s.pool.QueryRow, id, imageRunHistory)
}

func jobByIDWith(ctx context.Context, queryRow func(context.Context, string, ...any) pgx.Row, id string, imageRunHistory bool) (Job, error) {
	row := queryRow(ctx,
		`select `+jobSelectCols+` from jobs where id = $1::uuid
		 and (status <> 'deleted' or ($2::boolean and kind = 'image_run'))`,
		id, imageRunHistory)
	return scanJob(row)
}

// JobGetByName mirrors JobGetByID by the customer-facing slug. The
// partial unique index jobs_account_name_uniq (WHERE status<>'deleted')
// means the soft-tombstone is invisible to this lookup.
func (s *PgStore) JobGetByName(ctx context.Context, accountID, name string) (Job, error) {
	row := s.pool.QueryRow(ctx,
		`select `+jobSelectCols+` from jobs where account_id = $1::uuid and name = $2 and status <> 'deleted'`,
		accountID, name)
	return scanJob(row)
}

// JobListByAccount paginates the dashboard's primary index
// (jobs_account_idx: (account_id, created_at DESC)). limit / offset
// are passed verbatim to LIMIT/OFFSET — handler validates the bounds
// (limit > 0, limit <= 200, offset >= 0).
func (s *PgStore) JobListByAccount(ctx context.Context, accountID string, limit, offset int) ([]Job, error) {
	rows, err := s.pool.Query(ctx,
		`select `+jobSelectCols+` from jobs
		 where account_id = $1::uuid and status <> 'deleted' and kind <> 'image_run'
		 order by created_at desc
		 limit $2 offset $3`,
		accountID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("state: list jobs for account %s: %w", accountID, err)
	}
	defer rows.Close()
	return scanJobs(rows)
}

// JobListScheduled returns active recurring jobs in cursor order. The list is
// a candidate snapshot only; JobRunCreateScheduled re-checks every field under
// a row lock before advancing the cursor and inserting a run.
func (s *PgStore) JobListScheduled(ctx context.Context) ([]Job, error) {
	rows, err := s.pool.Query(ctx,
		`select `+jobSelectCols+` from jobs
		  where status = 'active' and kind = 'recurring' and cron_schedule is not null
		  order by coalesce(last_scheduled_at, created_at), id`)
	if err != nil {
		return nil, fmt.Errorf("state: list scheduled jobs: %w", err)
	}
	defer rows.Close()
	return scanJobs(rows)
}

// JobUpdate mutates the optional fields of a job row. nil pointers
// leave the column untouched (COALESCE guard). updated_at is stamped
// to now() unconditionally so the audit trail reflects the touch.
//
// Failure modes:
//   - ErrNotFound when the row is missing or soft-deleted.
//   - mapErr-wrapped CHECK violations on bad values.
func (s *PgStore) JobUpdate(ctx context.Context, id string, command []string, imageRef *string, ramMB, taskTimeoutSec, maxParallelism, retryMax *int, envOverrides json.RawMessage, status *string) (Job, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Job{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var lockedID string
	if err := tx.QueryRow(ctx, `select id::text from jobs where id = $1::uuid and status <> 'deleted' for update`, id).Scan(&lockedID); err != nil {
		return Job{}, mapErr(err)
	}
	active, err := sqlc.New().CustomerOperationJobHasOrdinaryActiveTasks(ctx, tx, mustPgUUID(id))
	if err != nil {
		return Job{}, err
	}
	if active {
		return Job{}, ErrConflict
	}
	// jsonb needs a non-nil byte slice for the COALESCE branch to
	// type-match (passing nil to a $N::jsonb column throws a
	// type-mismatch error). Empty json.RawMessage → nil-byte-slice
	// → maps to NULL → COALESCE keeps the existing value.
	var envOverridesArg any
	if len(envOverrides) > 0 {
		envOverridesArg = []byte(envOverrides)
	}
	row := tx.QueryRow(ctx,
		`update jobs set
		   command         = coalesce($2::text[],  command),
		   image_ref       = coalesce($3,          image_ref),
		   image_resolved_digest = case when $3 is null then image_resolved_digest else null end,
		   image_storage_key = case when $3 is null then image_storage_key else null end,
		   image_materialization_status = case when $3 is null then image_materialization_status else 'pending' end,
		   image_materialization_error = case when $3 is null then image_materialization_error else null end,
		   image_materialized_at = case when $3 is null then image_materialized_at else null end,
		   image_materialization_attempts = case when $3 is null then image_materialization_attempts else 0 end,
		   image_materialization_next_attempt_at = case when $3 is null then image_materialization_next_attempt_at else null end,
		   image_materialization_lease_owner = case when $3 is null then image_materialization_lease_owner else null end,
		   image_materialization_lease_until = case when $3 is null then image_materialization_lease_until else null end,
		   image_entrypoint = case when $3 is null then image_entrypoint else null end,
		   image_cmd       = case when $3 is null then image_cmd else null end,
		   ram_mb          = coalesce($4,          ram_mb),
		   task_timeout_s  = coalesce($5,          task_timeout_s),
		   max_parallelism = coalesce($6,          max_parallelism),
		   retry_max       = coalesce($7,          retry_max),
		   env_overrides   = coalesce($8::jsonb,   env_overrides),
		   status          = coalesce($9,          status),
		   -- Resuming a paused job starts its schedule now (H65).
		   last_scheduled_at = case when status = 'paused' and $9::text = 'active' and cron_schedule is not null
		                            then now() else last_scheduled_at end,
		   updated_at      = now()
		 where id = $1::uuid and status <> 'deleted'
		 returning `+jobSelectCols,
		id, command, imageRef, ramMB, taskTimeoutSec, maxParallelism, retryMax,
		envOverridesArg, status)
	job, err := scanJob(row)
	if err != nil {
		return Job{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Job{}, err
	}
	return job, nil
}

// JobUpdateWithSchedule updates a job and its schedule in one row mutation.
// A non-nil empty schedule removes recurring execution; any schedule or
// timezone change resets the scheduler cursor to the edit time.
func (s *PgStore) JobUpdateWithSchedule(ctx context.Context, id string, command []string, imageRef *string, ramMB, taskTimeoutSec, maxParallelism, retryMax *int, envOverrides json.RawMessage, status, schedule, timezone *string, policyOptions ...JobPolicyOptions) (Job, error) {
	var policies JobPolicyOptions
	if len(policyOptions) > 0 {
		policies = policyOptions[0]
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Job{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var lockedID string
	if err := tx.QueryRow(ctx, `select id::text from jobs where id = $1::uuid and status <> 'deleted' for update`, id).Scan(&lockedID); err != nil {
		return Job{}, mapErr(err)
	}
	active, err := sqlc.New().CustomerOperationJobHasOrdinaryActiveTasks(ctx, tx, mustPgUUID(id))
	if err != nil {
		return Job{}, err
	}
	if active {
		return Job{}, ErrConflict
	}
	var envOverridesArg any
	if len(envOverrides) > 0 {
		envOverridesArg = []byte(envOverrides)
	}
	row := tx.QueryRow(ctx,
		`update jobs set
		   command         = coalesce($2::text[],  command),
		   image_ref       = coalesce($3,          image_ref),
		   image_resolved_digest = case when $3 is null then image_resolved_digest else null end,
		   image_storage_key = case when $3 is null then image_storage_key else null end,
		   image_materialization_status = case when $3 is null then image_materialization_status else 'pending' end,
		   image_materialization_error = case when $3 is null then image_materialization_error else null end,
		   image_materialized_at = case when $3 is null then image_materialized_at else null end,
		   image_materialization_attempts = case when $3 is null then image_materialization_attempts else 0 end,
		   image_materialization_next_attempt_at = case when $3 is null then image_materialization_next_attempt_at else null end,
		   image_materialization_lease_owner = case when $3 is null then image_materialization_lease_owner else null end,
		   image_materialization_lease_until = case when $3 is null then image_materialization_lease_until else null end,
		   image_entrypoint = case when $3 is null then image_entrypoint else null end,
		   image_cmd       = case when $3 is null then image_cmd else null end,
		   ram_mb          = coalesce($4,          ram_mb),
		   task_timeout_s  = coalesce($5,          task_timeout_s),
		   max_parallelism = coalesce($6,          max_parallelism),
		   retry_max       = coalesce($7,          retry_max),
		   env_overrides   = coalesce($8::jsonb,   env_overrides),
		   status          = coalesce($9,          status),
		   cron_schedule   = case when $10::text is null then cron_schedule else nullif($10, '') end,
		   cron_timezone   = coalesce($11, cron_timezone),
		   kind            = case when $10::text is null then kind when $10 = '' then 'batch' else 'recurring' end,
		   -- Resuming a paused job starts its schedule now rather than
		   -- catching up every missed occurrence (bug hunt 2026-10-28 H65).
		   last_scheduled_at = case when $10::text is not null or $11::text is not null
		                              or (status = 'paused' and $9::text = 'active') then now() else last_scheduled_at end,
		   schedule_policy = coalesce($12::jsonb, schedule_policy),
 failure_rules = coalesce($13::jsonb, failure_rules),
 updated_at      = now()
		 where id = $1::uuid and status <> 'deleted'
		 returning `+jobSelectCols,
		id, command, imageRef, ramMB, taskTimeoutSec, maxParallelism, retryMax,
		envOverridesArg, status, schedule, timezone, policyJSON(policies.SchedulePolicy), policyJSON(policies.FailureRules))
	job, err := scanJob(row)
	if err != nil {
		return Job{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Job{}, err
	}
	return job, nil
}

// JobListPendingImageMaterialization returns active jobs whose source image
// has not yet produced a canonical ext4 artifact. The order is stable so a
// restart drains the oldest pending work first.
func (s *PgStore) JobListPendingImageMaterialization(ctx context.Context, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 64
	}
	rows, err := s.pool.Query(ctx,
		`select `+jobSelectCols+` from jobs
		  where status <> 'deleted'
		    and image_ref NOT LIKE 'gregale-source://%'
		   and image_materialization_status = 'pending'
		    and (image_materialization_next_attempt_at is null or image_materialization_next_attempt_at <= now())
		    and (image_materialization_lease_until is null or image_materialization_lease_until <= now())
		  order by updated_at asc, id asc
		  limit $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("state: list pending job image materializations: %w", err)
	}
	defer rows.Close()
	return scanJobs(rows)
}

// JobClaimImageMaterialization atomically claims one requested pending job.
// A direct notification must never claim a different row from the queue.
func (s *PgStore) JobClaimImageMaterialization(ctx context.Context, id, owner string, lease time.Duration) (Job, error) {
	if owner == "" {
		owner = "imaged"
	}
	if lease <= 0 {
		lease = 15 * time.Minute
	}
	row := s.pool.QueryRow(ctx,
		`update jobs set
		   image_materialization_attempts = image_materialization_attempts + 1,
		   image_materialization_lease_owner = $2,
		   image_materialization_lease_until = now() + $3::interval,
		   updated_at = now()
		 where id = $1::uuid
		   and status <> 'deleted'
		   and image_ref NOT LIKE 'gregale-source://%'
		   and image_materialization_status = 'pending'
		   and (image_materialization_next_attempt_at is null or image_materialization_next_attempt_at <= now())
		   and (image_materialization_lease_until is null or image_materialization_lease_until <= now())
		 returning `+jobSelectCols,
		id, owner, lease.String())
	return scanJob(row)
}

// JobClaimPendingImageMaterialization atomically claims up to limit pending
// jobs with a lease. FOR UPDATE SKIP LOCKED keeps multiple imaged nodes from
// pulling/building the same OCI image while allowing an expired lease to be
// reclaimed after a worker crash.
func (s *PgStore) JobClaimPendingImageMaterialization(ctx context.Context, limit int, owner string, lease time.Duration) ([]Job, error) {
	if limit <= 0 {
		limit = 64
	}
	if owner == "" {
		owner = "imaged"
	}
	if lease <= 0 {
		lease = 15 * time.Minute
	}
	rows, err := s.pool.Query(ctx,
		`with candidates as (
			select id as candidate_id from jobs
			 where status <> 'deleted'
			   and image_ref NOT LIKE 'gregale-source://%'
		   and image_materialization_status = 'pending'
			   and (image_materialization_next_attempt_at is null or image_materialization_next_attempt_at <= now())
			   and (image_materialization_lease_until is null or image_materialization_lease_until <= now())
			 order by updated_at asc, id asc
			 limit $1
			 for update skip locked
		)
		 update jobs j
		    set image_materialization_attempts = j.image_materialization_attempts + 1,
		        image_materialization_lease_owner = $2,
		        image_materialization_lease_until = now() + $3::interval,
		        updated_at = now()
		   from candidates c
		  where j.id = c.candidate_id
		 returning `+jobSelectCols,
		limit, owner, lease.String())
	if err != nil {
		return nil, fmt.Errorf("state: claim pending job image materializations: %w", err)
	}
	defer rows.Close()
	return scanJobs(rows)
}

// JobRenewImageMaterializationLease extends only the current live claim. An
// expired lease cannot be revived after another worker becomes eligible.
func (s *PgStore) JobRenewImageMaterializationLease(ctx context.Context, id, sourceRef, owner string, attempt int, lease time.Duration) error {
	if lease <= 0 {
		lease = 15 * time.Minute
	}
	tag, err := s.pool.Exec(ctx,
		`update jobs set image_materialization_lease_until = clock_timestamp() + $5::interval,
		        updated_at = now()
		 where id = $1::uuid and image_ref = $2 and status <> 'deleted'
		   and image_ref NOT LIKE 'gregale-source://%'
		   and image_materialization_status = 'pending'
		   and image_materialization_attempts = $4
		   and image_materialization_lease_owner = $3
		   and image_materialization_lease_until > clock_timestamp()`,
		id, sourceRef, owner, attempt, lease.String())
	if err != nil {
		return fmt.Errorf("state: renew job image materialization lease: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

// JobSetImageMaterialization is the general materialization state setter for
// setup and non-claiming compatibility callers. A ready row must carry both
// immutable identifiers; claimed workers use JobPublishImageMaterialization.
func (s *PgStore) JobSetImageMaterialization(ctx context.Context, id, sourceRef, status, resolvedDigest, storageKey, failure string) (Job, error) {
	if status != "pending" && status != "ready" && status != "failed" {
		return Job{}, fmt.Errorf("state: invalid job image materialization status %q", status)
	}
	if status == "ready" && (resolvedDigest == "" || storageKey == "") {
		return Job{}, fmt.Errorf("state: ready job image materialization requires digest and storage key")
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Job{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	row := tx.QueryRow(ctx,
		`update jobs set
		   image_materialization_status = $3,
		   image_resolved_digest = nullif($4, ''),
		   image_storage_key = nullif($5, ''),
		   image_materialization_error = nullif($6, ''),
		   image_materialized_at = case when $3 = 'ready' then now() else null end,
		   image_materialization_next_attempt_at = null,
		   image_materialization_lease_owner = null,
		   image_materialization_lease_until = null,
		   updated_at = now()
		 where id = $1::uuid and image_ref = $2 and status <> 'deleted'
		   and ($3 <> 'ready' or image_materialization_lease_owner is null)
		 returning `+jobSelectCols,
		id, sourceRef, status, resolvedDigest, storageKey, failure)
	job, err := scanJob(row)
	if err != nil {
		if status == "ready" && errors.Is(err, ErrNotFound) {
			var claimed bool
			if checkErr := tx.QueryRow(ctx, `select exists(select 1 from jobs
				where id = $1::uuid and image_ref = $2 and status <> 'deleted'
				  and image_materialization_lease_owner is not null)`, id, sourceRef).Scan(&claimed); checkErr != nil {
				return Job{}, checkErr
			}
			if claimed {
				return Job{}, ErrConflict
			}
		}
		return Job{}, err
	}
	if status == "failed" {
		if err := settleJobImageFailure(ctx, tx, id, failure); err != nil {
			return Job{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Job{}, err
	}
	return job, nil
}

// JobPublishImageMaterialization publishes a materialized image only if the
// worker still owns the live claim generation it built for. Stale attempts
// return ErrConflict and must discard their own per-attempt artifact.
func (s *PgStore) JobPublishImageMaterialization(ctx context.Context, id, sourceRef, owner string, attempt int, resolvedDigest, storageKey string) (Job, error) {
	if resolvedDigest == "" || storageKey == "" {
		return Job{}, fmt.Errorf("state: ready job image materialization requires digest and storage key")
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Job{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	job, err := publishJobImageTx(ctx, tx, id, sourceRef, owner, attempt, resolvedDigest, storageKey)
	if err != nil {
		return Job{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Job{}, err
	}
	return job, nil
}

// publishJobImageTx marks the claimed job's image ready at storageKey.
func publishJobImageTx(ctx context.Context, tx pgx.Tx, id, sourceRef, owner string, attempt int, resolvedDigest, storageKey string) (Job, error) {
	row := tx.QueryRow(ctx,
		`update jobs set
		   image_materialization_status = 'ready',
		   image_resolved_digest = $5,
		   image_storage_key = $6,
		   image_materialization_error = null,
		   image_materialized_at = now(),
		   image_materialization_next_attempt_at = null,
		   image_materialization_lease_owner = null,
		   image_materialization_lease_until = null,
		   updated_at = now()
		 where id = $1::uuid and image_ref = $2 and status <> 'deleted'
		   and image_ref NOT LIKE 'gregale-source://%'
		   and image_materialization_status = 'pending'
		   and image_materialization_attempts = $4
		   and image_materialization_lease_owner = $3
		   and image_materialization_lease_until > now()
		 returning `+jobSelectCols,
		id, sourceRef, owner, attempt, resolvedDigest, storageKey)
	job, err := scanJob(row)
	if errors.Is(err, ErrNotFound) {
		var exists bool
		if checkErr := tx.QueryRow(ctx, `select exists(select 1 from jobs where id = $1::uuid and status <> 'deleted')`, id).Scan(&exists); checkErr != nil {
			return Job{}, checkErr
		}
		if !exists {
			return Job{}, ErrNotFound
		}
		return Job{}, ErrConflict
	}
	if err != nil {
		return Job{}, err
	}
	return job, nil
}

// JobRecordImageMaterializationFailure records a failed attempt and keeps the
// row pending until maxAttempts is reached. The lease is always released so a
// later worker can retry after retryAt; terminal failures remain visible to
// customers through image_materialization_status=failed.
func (s *PgStore) JobRecordImageMaterializationFailure(ctx context.Context, id, sourceRef, owner, reason string, retryAt time.Time, maxAttempts int) (Job, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Job{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Without the cast, a CASE of null and a bare parameter is text, and
	// Postgres refuses to store it in a timestamptz column (SQLSTATE 42804).
	row := tx.QueryRow(ctx,
		`update jobs set
		   image_materialization_status = case when image_materialization_attempts >= $6 then 'failed' else 'pending' end,
		   image_materialization_error = nullif($4, ''),
		   image_materialization_next_attempt_at = case when image_materialization_attempts >= $6 then null else $5::timestamptz end,
		   image_materialization_lease_owner = null,
		   image_materialization_lease_until = null,
		   image_materialized_at = null,
		   updated_at = now()
		 where id = $1::uuid and image_ref = $2 and status <> 'deleted'
		   and image_materialization_lease_owner = $3
		   and image_materialization_lease_until > now()
		 returning `+jobSelectCols,
		id, sourceRef, owner, reason, retryAt.UTC(), maxAttempts)
	job, err := scanJob(row)
	if err != nil {
		return Job{}, err
	}
	if job.ImageMaterializationStatus == "failed" {
		if err := settleJobImageFailure(ctx, tx, id, reason); err != nil {
			return Job{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Job{}, err
	}
	return job, nil
}

// settleJobImageFailure closes queued work in the same transaction as the
// terminal image transition. A run cannot otherwise be dispatched or finish.
func settleJobImageFailure(ctx context.Context, tx pgx.Tx, jobID, reason string) error {
	rows, err := tx.Query(ctx, `update job_tasks t set status = 'failed', exit_code = 1,
	    error_class = 'infra', error_message = $2, finished_at = now(), next_attempt_at = null
	    from job_runs r where t.run_id = r.id and r.job_id = $1::uuid
	    and t.status = 'queued' returning t.run_id::text`, jobID, reason)
	if err != nil {
		return err
	}
	runIDs := make(map[string]struct{})
	for rows.Next() {
		var runID string
		if err := rows.Scan(&runID); err != nil {
			rows.Close()
			return err
		}
		runIDs[runID] = struct{}{}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for runID := range runIDs {
		if _, err := queryJobRunRecompute(ctx, tx, runID, false); err != nil {
			return err
		}
	}
	return nil
}

// JobSoftDelete holds the job row lock, preventing a concurrent run-create
// from slipping between the active-work check and the status change. Queued
// runs are protected as well as live instances; both would be stranded by
// deleting the template. The existing database helper retains its own
// live-instance guard as a final defense.
func (s *PgStore) JobSoftDelete(ctx context.Context, id string) (deleted bool, hasLiveInstances bool, err error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var currentStatus string
	if err := tx.QueryRow(ctx, `select status from jobs where id = $1::uuid for update`, id).Scan(&currentStatus); err != nil {
		return false, false, mapErr(err)
	}
	if currentStatus == "deleted" {
		return false, false, nil
	}
	// The job row lock serializes this check with JobRunCreate. A queued run
	// has no instance yet, but deleting its template would strand it forever.
	var active bool
	if err := tx.QueryRow(ctx, `select
	    exists(select 1 from job_runs r join job_tasks t on t.run_id = r.id
	      where r.job_id = $1::uuid and t.status in ('queued','claimed'))
	    or exists(select 1 from instances where job_id = $1::uuid and kind = 'job_task'
	      and state in ('waking','cold_booting','running'))`, id).Scan(&active); err != nil {
		return false, false, err
	}
	if active {
		return false, true, nil
	}
	var flipped bool
	if err := tx.QueryRow(ctx, `select soft_delete_job_if_no_live_instances($1::uuid)`, id).Scan(&flipped); err != nil {
		return false, false, mapErr(err)
	}
	if !flipped {
		return false, true, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return false, false, err
	}
	return true, false, nil
}

// JobCountByAccount counts the non-deleted jobs on the account.
// Used by apid's admission-control gate (JobMaxPerAccount enforcement
// happens in apid, not here — this is the read primitive).
func (s *PgStore) JobCountByAccount(ctx context.Context, accountID string) (int, error) {
	var count int
	err := s.pool.QueryRow(ctx,
		`select count(*) from jobs where account_id = $1::uuid and status <> 'deleted' and kind <> 'image_run'`,
		accountID,
	).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("state: count jobs for account %s: %w", accountID, err)
	}
	return count, nil
}

// JobConcurrentByAccount counts the live job_task instances on the
// account (instances.kind='job_task' AND state IN ('waking',
// 'cold_booting','running')).
// Used by dispatch as a read-only fast path; CreateAndClaimJobInstance is the
// authoritative transactional cap check.
func (s *PgStore) JobConcurrentByAccount(ctx context.Context, accountID string) (int, error) {
	// job_task instances carry job_id (no app_id); we resolve the
	// owning account via the FK to jobs. The state predicate
	// matches the soft-delete helper (00576) so terminal instances
	// never count against the cap.
	var count int
	err := s.pool.QueryRow(ctx,
		`select count(*) from instances i
		   join jobs     j on j.id = i.job_id
		  where j.account_id = $1::uuid
		    and i.kind       = 'job_task'
		    and i.state      in ('waking', 'cold_booting', 'running')`,
		accountID,
	).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("state: count concurrent jobs for account %s: %w", accountID, err)
	}
	return count, nil
}

// --- job_runs --------------------------------------------------------

// JobRunCreate inserts a job_runs row + fans out `tasks` rows in
// job_tasks, all inside one transaction. The fan-out uses
// generate_series so a 5000-task run is one INSERT, not 5000.
//
// Returned slice: task_index 0..N-1, all status='queued'. The caller
// uses this to echo the slice back without a second round-trip.
//
// Failure modes:
//   - ErrNotFound when the parent job_id is gone or belongs to another account.
//   - mapErr-wrapped CHECK violations on bad tasks / parallelism.
//   - mapErr-wrapped FK violations on accountID.
func (s *PgStore) JobRunCreate(ctx context.Context, jobID, accountID, triggerKind string, parallelism, retryMaxOverride, taskTimeoutOverride *int, envOverrides json.RawMessage, tasks int, options ...JobRunOptions) (JobRun, []JobTask, error) {
	var opts JobRunOptions
	if len(options) > 0 {
		opts = options[0]
	}
	if len(envOverrides) == 0 {
		envOverrides = json.RawMessage("{}")
	}
	var commandArgs any
	var inputs []JobInput
	inputManifestURI, inputManifestSHA256 := "", ""
	runID, exclusiveOperationID := "", ""
	var exclusiveGeneration int64
	executionClass := "standard"
	failurePolicy := "continue"
	var eligibleAt, latestStartAt *time.Time
	if len(options) > 0 && options[0].CommandArgs != nil {
		commandArgs = *options[0].CommandArgs
	}
	if len(options) > 0 {
		inputs = options[0].Inputs
		runID = options[0].ID
		exclusiveOperationID = options[0].ExclusiveOperationID
		exclusiveGeneration = options[0].ExclusiveGeneration
		inputManifestURI, inputManifestSHA256 = options[0].InputManifestURI, options[0].InputManifestSHA256
		if options[0].ExecutionClass != "" {
			executionClass = options[0].ExecutionClass
		}
		if options[0].FailurePolicy != "" {
			failurePolicy = options[0].FailurePolicy
		}
		eligibleAt, latestStartAt = options[0].EligibleAt, options[0].LatestStartAt
	}
	if (exclusiveOperationID == "") != (exclusiveGeneration == 0) {
		return JobRun{}, nil, ErrInvalidArgument
	}
	if runID != "" {
		if _, err := uuid.Parse(runID); err != nil {
			return JobRun{}, nil, ErrInvalidArgument
		}
	}
	if len(inputs) > 0 && len(inputs) != tasks {
		return JobRun{}, nil, fmt.Errorf("state: input count %d must equal tasks %d", len(inputs), tasks)
	}
	if err := validateJobRunProcess(opts); err != nil {
		return JobRun{}, nil, err
	}
	if err := validateJobRunAttach(opts, tasks, retryMaxOverride); err != nil {
		return JobRun{}, nil, err
	}
	manifestVersion, inputDigest := jobInputDigest(inputs)
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return JobRun{}, nil, fmt.Errorf("state: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() //nolint:errcheck // no-op after Commit
	var imageStatus, imageKey string
	if err := tx.QueryRow(ctx, `select image_materialization_status, coalesce(image_storage_key, '') from jobs
	    where id = $1::uuid and account_id = $2::uuid and status <> 'deleted' for update`, jobID, accountID).Scan(&imageStatus, &imageKey); err != nil {
		return JobRun{}, nil, mapErr(err)
	}
	if imageStatus == "failed" {
		return JobRun{}, nil, ErrConflict
	}
	if opts.ExpectedImageStorageKey != "" && (imageStatus != "ready" || imageKey != opts.ExpectedImageStorageKey) {
		return JobRun{}, nil, ErrConflict
	}
	if opts.HostedPin != nil {
		if err := s.checkHostedJobRun(ctx, tx, jobID, accountID, opts.HostedPin); err != nil {
			return JobRun{}, nil, err
		}
	}
	if exclusiveOperationID != "" {
		var owned string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM exclusive_work_operations
			WHERE id=$1::uuid AND account_id=$2::uuid AND job_id=$3::uuid
			  AND state='running' AND generation=$4
			  AND lease_expires_at > clock_timestamp()
			  AND attempt_deadline > clock_timestamp()
			FOR UPDATE`, exclusiveOperationID, accountID, jobID, exclusiveGeneration).Scan(&owned); err != nil {
			return JobRun{}, nil, mapErr(err)
		}
	}

	// 1. Insert the run row. Parallelism is NOT NULL on job_runs, so a
	// nil per-run override must be materialized from jobs.max_parallelism.
	// Materialize effective retry and timeout values now. Later edits to the
	// job definition cannot change this run's behavior or reported contract.
	// INSERT ... SELECT keeps the default lookup and insert atomic, and the
	// account predicate prevents a caller from pairing another tenant's job
	// with its own account row.
	row := tx.QueryRow(ctx,
		`insert into job_runs (id, job_id, account_id, trigger_kind, env_overrides,
		                       tasks, parallelism, retry_max, task_timeout_s, command,
		                       execution_class, eligible_at, latest_start_at, failure_policy,
		                       input_manifest_version, input_digest,
		                       image_ref_snapshot, image_resolved_digest_snapshot,
		                       image_storage_key_snapshot, ram_mb_snapshot,
		                       effective_env_snapshot, input_manifest_uri,
						input_manifest_sha256, failure_rules, exclusive_operation_id, exclusive_generation,
		                       process_user, process_workdir)
		 select coalesce(nullif($19, '')::uuid, gen_random_uuid()), j.id, $2::uuid, $3, $4::jsonb, $5,
		        coalesce($6, j.max_parallelism), coalesce($7, j.retry_max),
		        coalesce($8, j.task_timeout_s),
		        case when $9::text[] is null then j.command
		             else j.command[1:1] || $9::text[] end,
		        $10, $11, $12, $13, $14, nullif($15, ''),
		        j.image_ref, j.image_resolved_digest, j.image_storage_key,
		        coalesce($24::int, j.ram_mb), j.env_overrides || $4::jsonb,
		        nullif($16, ''), nullif($17, ''), coalesce($18::jsonb, j.failure_rules), nullif($20, '')::uuid, nullif($21::bigint, 0),
		        nullif($22, ''), nullif($23, '')
		   from jobs j
		  where j.id = $1::uuid
		    and j.account_id = $2::uuid
		    and j.status <> 'deleted'
		 returning `+jobRunSelectCols,
		jobID, accountID, triggerKind, []byte(envOverrides),
		tasks, parallelism, retryMaxOverride, taskTimeoutOverride, commandArgs,
		executionClass, eligibleAt, latestStartAt, failurePolicy,
		manifestVersion, inputDigest, inputManifestURI, inputManifestSHA256,
		policyJSON(opts.FailureRules), runID, exclusiveOperationID, exclusiveGeneration,
		opts.ProcessUser, opts.ProcessWorkdir, opts.RAMMB)
	run, err := scanJobRun(row)
	if err != nil {
		// mapErr unwraps FK violations + ErrNoRows to ErrNotFound.
		// 23503 (foreign_key_violation) on a missing jobs.id or
		// accounts.id surfaces as ErrNotFound via the standard
		// mapping in pgstore (look up the pgerrcode branch).
		return JobRun{}, nil, mapErr(err)
	}

	// 2. Fan out the task rows. generate_series is one INSERT, not
	//    N — a 5000-task run stays at one round-trip.
	var fanoutErr error
	if len(inputs) == 0 {
		_, fanoutErr = tx.Exec(ctx,
			`insert into job_tasks (run_id, task_index, status)
			 select $1::uuid, g, 'queued' from generate_series(0, $2 - 1) g`,
			run.ID, tasks)
	} else {
		ids := make([]string, len(inputs))
		refs := make([]string, len(inputs))
		for i, input := range inputs {
			ids[i], refs[i] = input.ID, input.Ref
		}
		_, fanoutErr = tx.Exec(ctx,
			`insert into job_tasks (run_id, task_index, status, input_id, input_ref)
			 select $1::uuid, ordinality::int - 1, 'queued', input_id, input_ref
			 from unnest($2::text[], $3::text[]) with ordinality as i(input_id, input_ref, ordinality)`,
			run.ID, ids, refs)
	}
	if fanoutErr != nil {
		return JobRun{}, nil, fmt.Errorf("state: fan out tasks for run %s: %w", run.ID, fanoutErr)
	}
	if err := insertJobRunAttach(ctx, tx, run.ID, opts.Attach); err != nil {
		return JobRun{}, nil, err
	}

	// 3. Read the fanned-out tasks back so the caller can echo them.
	//    Sorted by task_index so the slice is deterministic.
	rows, err := tx.Query(ctx,
		`select `+jobTaskSelectCols+` from job_tasks
		  where run_id = $1::uuid order by task_index`,
		run.ID,
	)
	if err != nil {
		return JobRun{}, nil, fmt.Errorf("state: read fanned tasks for run %s: %w", run.ID, err)
	}
	fanned, err := scanJobTasks(rows)
	rows.Close()
	if err != nil {
		return JobRun{}, nil, fmt.Errorf("state: scan fanned tasks: %w", err)
	}

	if pin := opts.HostedPin; pin != nil && pin.Approval != nil {
		if err := consumeHostedJobApproval(ctx, tx, jobID, accountID, pin.AppID, *pin.Approval); err != nil {
			return JobRun{}, nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return JobRun{}, nil, fmt.Errorf("state: commit job run create: %w", err)
	}
	return run, fanned, nil
}

// JobRunReplayFailed atomically selects failed inputs from a terminal source
// and creates a linked run. The current image must resolve to the same digest
// so replay never silently runs the old command against different bits.
func (s *PgStore) JobRunReplayFailed(ctx context.Context, sourceRunID, accountID string) (JobRun, []JobTask, error) {
	if owned, err := s.ciJobRunOwned(ctx, accountID, sourceRunID); err != nil || owned {
		if err == nil {
			err = ErrConflict
		}
		return JobRun{}, nil, err
	}
	if owned, err := sqlc.New().CustomerOperationJobOwned(ctx, s.pool, mustPgUUID(sourceRunID)); err != nil || owned {
		if err == nil {
			err = ErrConflict
		}
		return JobRun{}, nil, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return JobRun{}, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	source, err := scanJobRun(tx.QueryRow(ctx, `select `+jobRunSelectCols+` from job_runs
		where id = $1::uuid and account_id = $2::uuid for update`, sourceRunID, accountID))
	if err != nil {
		return JobRun{}, nil, err
	}
	if source.FinishedAt == nil {
		return JobRun{}, nil, ErrConflict
	}
	// An interactive run (ADR-1330) is not replayed: a replay would run the
	// command again with no client attached.
	var interactive bool
	if err := tx.QueryRow(ctx, `select exists(select 1 from job_run_attach_sessions where run_id = $1::uuid)`,
		sourceRunID).Scan(&interactive); err != nil {
		return JobRun{}, nil, err
	}
	if interactive {
		return JobRun{}, nil, ErrConflict
	}
	job, err := scanJob(tx.QueryRow(ctx, `select `+jobSelectCols+` from jobs
		where id = $1::uuid and account_id = $2::uuid and status = 'active' for update`, source.JobID, accountID))
	if err != nil {
		return JobRun{}, nil, err
	}
	if job.ImageMaterializationStatus != "ready" || job.ImageStorageKey == "" ||
		source.ImageRefSnapshot == "" || source.ImageResolvedDigestSnapshot == "" ||
		source.ImageResolvedDigestSnapshot != job.ImageResolvedDigest ||
		source.ImageRefSnapshot != job.ImageRef {
		return JobRun{}, nil, ErrConflict
	}
	rows, err := tx.Query(ctx, `select `+jobTaskSelectCols+` from job_tasks
		where run_id = $1::uuid
		order by task_index for update nowait`, sourceRunID)
	if err != nil {
		return JobRun{}, nil, err
	}
	sourceTasks, err := scanJobTasks(rows)
	rows.Close()
	if err != nil {
		return JobRun{}, nil, err
	}
	failed := make([]JobTask, 0, len(sourceTasks))
	for _, task := range sourceTasks {
		switch task.Status {
		case "failed", "timeout", "oom", "cancelled":
			failed = append(failed, task)
		case "queued", "claimed":
			return JobRun{}, nil, ErrConflict
		}
	}
	if len(failed) == 0 {
		return JobRun{}, nil, ErrConflict
	}
	command := source.Command
	if command == nil {
		command = job.Command
	}
	retryMax, timeout := job.RetryMax, job.TaskTimeoutS
	if source.RetryMax != nil {
		retryMax = *source.RetryMax
	}
	if source.TaskTimeoutS != nil {
		timeout = *source.TaskTimeoutS
	}
	ramMB := job.RAMMB
	if source.RAMMBSnapshot != nil {
		ramMB = *source.RAMMBSnapshot
	}
	effectiveEnv := source.EffectiveEnvSnapshot
	if len(effectiveEnv) == 0 {
		effectiveEnv, err = jobEffectiveEnv(job.EnvOverrides, source.EnvOverrides)
		if err != nil {
			return JobRun{}, nil, err
		}
	}
	inputs := make([]JobInput, len(failed))
	for i, task := range failed {
		inputs[i] = JobInput{ID: task.InputID, Ref: task.InputRef}
	}
	manifestVersion, digest := 0, ""
	if source.InputManifestVersion > 0 {
		manifestVersion, digest = jobInputDigest(inputs)
	}
	run, err := scanJobRun(tx.QueryRow(ctx, `insert into job_runs (
		job_id, account_id, trigger_kind, env_overrides, tasks, parallelism,
		retry_max, task_timeout_s, command, failure_policy, input_manifest_version,
		input_digest, image_ref_snapshot, image_resolved_digest_snapshot,
		image_storage_key_snapshot, ram_mb_snapshot, effective_env_snapshot, source_run_id, failure_rules,
		process_user, process_workdir)
		values ($1::uuid,$2::uuid,'manual',$3::jsonb,$4,$5,$6,$7,$8,$9,$10,
			nullif($11,''),$12,$13,$14,$15,$16::jsonb,$17::uuid,$18::jsonb,nullif($19,''),nullif($20,''))
		returning `+jobRunSelectCols,
		job.ID, accountID, []byte(source.EnvOverrides), len(failed), source.Parallelism,
		retryMax, timeout, command, source.FailurePolicy, manifestVersion, digest,
		job.ImageRef, job.ImageResolvedDigest, job.ImageStorageKey, ramMB,
		[]byte(effectiveEnv), sourceRunID, policyJSON(source.FailureRules),
		source.ProcessUser, source.ProcessWorkdir))
	if err != nil {
		return JobRun{}, nil, err
	}
	fanned := make([]JobTask, 0, len(failed))
	for i, task := range failed {
		// A replay of a replay keeps the root run's partition index.
		origin := task.TaskIndex
		if task.SourceTaskIndex != nil {
			origin = *task.SourceTaskIndex
		}
		created, err := scanJobTask(tx.QueryRow(ctx, `insert into job_tasks
			(run_id,task_index,status,input_id,input_ref,source_task_index)
			values ($1::uuid,$2,'queued',nullif($3,''),nullif($4,''),$5)
			returning `+jobTaskSelectCols,
			run.ID, i, task.InputID, task.InputRef, origin))
		if err != nil {
			return JobRun{}, nil, err
		}
		fanned = append(fanned, created)
	}
	sourceIndexes := make([]int32, len(failed))
	for i, task := range failed {
		sourceIndexes[i] = int32(task.TaskIndex) //nolint:gosec // task indexes are bounded by tasks per run
	}
	if err := replayJobPrefixRunTx(ctx, tx, sourceRunID, run.ID, sourceIndexes); err != nil {
		return JobRun{}, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return JobRun{}, nil, err
	}
	return run, fanned, nil
}

// JobRunCreateScheduled is retained for callers that do not carry a nominal
// schedule boundary. New scheduler code uses JobRunCreateScheduledOccurrence.
func (s *PgStore) JobRunCreateScheduled(ctx context.Context, jobID, schedule, timezone string, expectedLastScheduledAt *time.Time, firedAt time.Time) (JobRun, bool, error) {
	return s.JobRunCreateScheduledOccurrence(ctx, jobID, schedule, timezone, expectedLastScheduledAt, firedAt, JobScheduledOccurrenceOptions{ScheduledFor: firedAt})
}

// JobRunCreateScheduledOccurrence atomically advances the schedule cursor,
// persists one decision record, and optionally creates the scheduled run.
// The job row lock fences duplicate schedulers and policy edits.
func (s *PgStore) JobRunCreateScheduledOccurrence(ctx context.Context, jobID, schedule, timezone string, expectedLastScheduledAt *time.Time, firedAt time.Time, options JobScheduledOccurrenceOptions) (JobRun, bool, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return JobRun{}, false, fmt.Errorf("state: begin scheduled job run tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	job, err := scanJob(tx.QueryRow(ctx, `select `+jobSelectCols+` from jobs where id = $1::uuid for update`, jobID))
	if errors.Is(err, pgx.ErrNoRows) {
		return JobRun{}, false, nil
	}
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return JobRun{}, false, nil
		}
		return JobRun{}, false, fmt.Errorf("state: lock scheduled job %s: %w", jobID, err)
	}
	var managed bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM exclusive_work_trigger_bindings WHERE source='job_schedule' AND trigger_id=$1::uuid AND job_id=$1::uuid)`, jobID).Scan(&managed); err != nil {
		return JobRun{}, false, fmt.Errorf("state: check managed schedule binding for Job %s: %w", jobID, err)
	}
	if managed && options.Disposition == "" {
		return JobRun{}, false, nil
	}
	if job.Status != "active" || job.Kind != "recurring" || job.CronSchedule != schedule || job.CronTimezone != timezone ||
		!sameTimePointer(job.LastScheduledAt, expectedLastScheduledAt) ||
		(options.ScheduleRevision > 0 && job.ScheduleRevision != options.ScheduleRevision) {
		return JobRun{}, false, nil
	}
	firedAt = firedAt.UTC()
	if expectedLastScheduledAt != nil && !firedAt.After(*expectedLastScheduledAt) {
		return JobRun{}, false, nil
	}
	scheduledFor := options.ScheduledFor.UTC()
	if options.ScheduledFor.IsZero() {
		scheduledFor = firedAt
	}
	if expectedLastScheduledAt != nil && !scheduledFor.After(*expectedLastScheduledAt) {
		return JobRun{}, false, nil
	}
	policy := job.SchedulePolicy
	if policy == nil {
		policy = &workpolicy.SchedulePolicy{Version: workpolicy.Version, Overlap: "allow", MissedRuns: "skip"}
	}
	deadline := policy.Deadline(scheduledFor)

	status, reason, blocker := "queued", "", ""
	if options.Disposition != "" {
		// skipped_overlap is decided by the caller for prefix jobs, whose
		// listings the store's overlap check cannot see (ADR-20261211103408).
		if options.Disposition != "coalesced" && options.Disposition != "missed_deadline" && options.Disposition != "skipped_overlap" {
			return JobRun{}, false, ErrInvalidArgument
		}
		status, reason = options.Disposition, options.Reason
	} else if workpolicy.DeadlineMissed(deadline, firedAt) {
		status, reason = "missed_deadline", "start deadline expired before the scheduler could dispatch the occurrence"
	}
	if status == "queued" && policy.Overlap != "allow" {
		var activeOccurrence string
		err = tx.QueryRow(ctx, `select coalesce(occurrence_id::text, '') from job_runs
			where job_id = $1::uuid and trigger_kind = 'scheduled' and aggregate_status in ('queued','running')
			order by created_at asc limit 1`, jobID).Scan(&activeOccurrence)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return JobRun{}, false, err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			blocker = activeOccurrence
			if policy.Overlap == "skip" {
				status, reason = "skipped_overlap", "an earlier scheduled run for this job is still active"
			} else {
				status, reason = "waiting_replacement", "replacement is waiting for the earlier scheduled run to stop"
			}
		}
	}
	if _, err := tx.Exec(ctx, `update jobs set last_scheduled_at = $2 where id = $1::uuid`, jobID, scheduledFor); err != nil {
		return JobRun{}, false, fmt.Errorf("state: advance scheduled job cursor: %w", err)
	}
	var occurrenceID string
	err = tx.QueryRow(ctx, `insert into schedule_occurrences (
		account_id, job_id, schedule_revision, scheduled_for, start_deadline_at,
		schedule_policy, status, reason, blocking_occurrence_id)
		values ($1::uuid,$2::uuid,$3,$4,$5,$6::jsonb,$7,$8,nullif($9,'')::uuid)
		returning id::text`, job.AccountID, jobID, job.ScheduleRevision, scheduledFor, deadline,
		policyJSON(policy), status, reason, blocker).Scan(&occurrenceID)
	if err != nil {
		return JobRun{}, false, fmt.Errorf("state: record scheduled job occurrence: %w", err)
	}
	if status != "queued" {
		if err := tx.Commit(ctx); err != nil {
			return JobRun{}, false, err
		}
		return JobRun{}, false, nil
	}
	envOverrides := job.EnvOverrides
	if len(envOverrides) == 0 {
		envOverrides = []byte(`{}`)
	}
	run, err := scanJobRun(tx.QueryRow(ctx,
		`insert into job_runs (job_id, account_id, trigger_kind, env_overrides,
		                       tasks, parallelism, retry_max, task_timeout_s, command,
		                       image_ref_snapshot, image_resolved_digest_snapshot,
		                       image_storage_key_snapshot, ram_mb_snapshot,
		                       effective_env_snapshot, failure_rules, occurrence_id, start_deadline_at)
		 select $1::uuid, $2::uuid, 'scheduled', $3::jsonb, 1, $4,
		        j.retry_max, j.task_timeout_s, j.command,
		        j.image_ref, j.image_resolved_digest, j.image_storage_key,
		        j.ram_mb, j.env_overrides || $3::jsonb, j.failure_rules, $5::uuid, $6
		   from jobs j where j.id = $1::uuid
		 returning `+jobRunSelectCols,
		jobID, job.AccountID, envOverrides, job.MaxParallelism, occurrenceID, deadline))
	if err != nil {
		return JobRun{}, false, fmt.Errorf("state: create scheduled job run: %w", mapErr(err))
	}
	if _, err := tx.Exec(ctx, `update schedule_occurrences set job_run_id=$2::uuid where id=$1::uuid`, occurrenceID, run.ID); err != nil {
		return JobRun{}, false, err
	}
	if _, err := tx.Exec(ctx,
		`insert into job_tasks (run_id, task_index, status) values ($1::uuid, 0, 'queued')`, run.ID); err != nil {
		return JobRun{}, false, fmt.Errorf("state: fan out scheduled job run %s: %w", run.ID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return JobRun{}, false, fmt.Errorf("state: commit scheduled job run %s: %w", run.ID, err)
	}
	return run, true, nil
}

// JobScheduleAdvanceOccurrence advances a managed schedule's optimistic
// cursor without creating an unmanaged JobRun. The caller admits the stable
// schedule occurrence through exclusive operation storage first.
func (s *PgStore) JobScheduleAdvanceOccurrence(ctx context.Context, jobID, schedule, timezone string, expectedLastScheduledAt *time.Time, firedAt time.Time) (bool, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, fmt.Errorf("state: begin managed scheduled Job occurrence tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var claimed string
	err = tx.QueryRow(ctx, `UPDATE jobs
		SET last_scheduled_at=$5
		WHERE id=$1::uuid AND status='active' AND kind='recurring'
		  AND cron_schedule=$2 AND cron_timezone=$3
		  AND last_scheduled_at IS NOT DISTINCT FROM $4::timestamptz
		  AND ($4::timestamptz IS NULL OR $5 > $4::timestamptz)
		RETURNING id::text`, jobID, schedule, timezone, expectedLastScheduledAt, firedAt.UTC()).Scan(&claimed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("state: advance managed schedule for Job %s: %w", jobID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("state: commit managed schedule cursor for Job %s: %w", jobID, err)
	}
	return true, nil
}

// JobRunGetByID returns ErrNotFound when the row is missing.
func (s *PgStore) JobRunGetByID(ctx context.Context, id string) (JobRun, error) {
	row := s.pool.QueryRow(ctx,
		`select `+jobRunSelectCols+` from job_runs where id = $1::uuid`, id)
	return scanJobRun(row)
}

func (s *PgStore) JobRunListByExclusiveOperation(ctx context.Context, accountID, operationID string) ([]JobRun, error) {
	rows, err := s.pool.Query(ctx, `select `+jobRunSelectCols+` from job_runs
		where account_id=$1::uuid and exclusive_operation_id=$2::uuid
		order by exclusive_generation`, accountID, operationID)
	if err != nil {
		return nil, fmt.Errorf("state: list exclusive operation Job runs: %w", err)
	}
	defer rows.Close()
	return scanJobRuns(rows)
}

// JobRunListByJob paginates the per-job run list (job_runs_job_idx).
func (s *PgStore) JobRunListByJob(ctx context.Context, jobID string, limit, offset int) ([]JobRun, error) {
	rows, err := s.pool.Query(ctx,
		`select `+jobRunSelectCols+` from job_runs
		  where job_id = $1::uuid
		  order by created_at desc
		  limit $2 offset $3`,
		jobID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("state: list runs for job %s: %w", jobID, err)
	}
	defer rows.Close()
	return scanJobRuns(rows)
}

// JobRunListByAccount paginates the per-account run list
// (job_runs_account_idx).
func (s *PgStore) JobRunListByAccount(ctx context.Context, accountID string, limit, offset int) ([]JobRun, error) {
	rows, err := s.pool.Query(ctx,
		`select `+jobRunSelectCols+` from job_runs
		  where account_id = $1::uuid
		  order by created_at desc
		  limit $2 offset $3`,
		accountID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("state: list runs for account %s: %w", accountID, err)
	}
	defer rows.Close()
	return scanJobRuns(rows)
}

// JobRunListActive keeps the operator incident query bounded to work that can
// still hold scheduler capacity. The optional account filter uses the existing
// partial active index; the fleet view is intentionally capped by the caller.
func (s *PgStore) JobRunListActive(ctx context.Context, accountID string, limit, offset int) ([]JobRun, error) {
	query := `select ` + jobRunSelectCols + ` from job_runs
		  where aggregate_status in ('queued', 'running')
		  order by created_at desc
		  limit $1 offset $2`
	args := []any{limit, offset}
	if accountID != "" {
		query = `select ` + jobRunSelectCols + ` from job_runs
		  where account_id = $1::uuid
		    and aggregate_status in ('queued', 'running')
		  order by created_at desc
		  limit $2 offset $3`
		args = []any{accountID, limit, offset}
	}
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("state: list active runs: %w", err)
	}
	defer rows.Close()
	return scanJobRuns(rows)
}

// JobRunRecompute recomputes the denormalised counter columns + the
// aggregate_status in a single SQL. The CASE chain reads every
// transition once per recompute; for a 5000-task run that's one
// table scan (job_tasks_run_idx covers it).
//
// The aggregate_status precedence (highest to lowest) is:
//   - any 'running' task                      → 'running'
//   - else any non-terminal ('queued'|'claimed') → 'running'
//   - else tasks_cancelled > 0 (and no failed) → 'cancelled'
//   - else tasks_failed > 0 (and no dead-letter) → 'failed'
//   - else dead_letter_count > 0              → 'dead_letter'
//   - else all succeeded                      → 'succeeded'
//
// The started_at / finished_at columns are stamped alongside so the
// terminal-pair CHECK constraint (job_runs_terminal_pair_chk) stays
// satisfied. finished_at is NULL while the run is non-terminal — it
// is stamped to now() on the first terminal recompute.
func (s *PgStore) JobRunRecompute(ctx context.Context, runID string) (JobRun, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return JobRun{}, fmt.Errorf("state: begin job run recompute: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Lock the run before counting its tasks. Concurrent recomputes then count
	// in turn, so one that read a task before its retry cannot write its stale
	// verdict over the reopened run (PulseWatch F7).
	if _, err := sqlc.New().LockCustomerOperationJobRun(ctx, tx, mustPgUUID(runID)); err != nil {
		return JobRun{}, mapErr(err)
	}
	if owned, err := sqlc.New().CustomerOperationJobOwned(ctx, tx, mustPgUUID(runID)); err != nil {
		return JobRun{}, err
	} else if owned {
		if _, _, err := lockOperationJobTx(ctx, tx, runID); err != nil {
			return JobRun{}, err
		}
	}
	_, err = tx.Exec(ctx, `update job_tasks t set status = 'cancelled',
		error_class = 'cancelled', error_message = 'fail_fast after permanent task failure',
		finished_at = now()
	where t.run_id = $1::uuid and t.status = 'queued'
	  and exists (
		select 1 from job_runs r join jobs j on j.id = r.job_id
		where r.id = t.run_id and r.failure_policy = 'fail_fast'
		  and exists (select 1 from job_tasks failed
		              where failed.run_id = r.id
		                and failed.status in ('failed', 'timeout', 'oom')
		                and (failed.work_decision->>'action' in ('fail_partition', 'dead_letter') OR
 ((failed.work_decision is null or failed.work_decision->>'action' = 'retry') and failed.attempt > coalesce(r.retry_max, j.retry_max))))
	  )`, runID)
	if err != nil {
		return JobRun{}, fmt.Errorf("state: cancel unstarted fail-fast tasks: %w", err)
	}
	run, err := queryJobRunRecompute(ctx, tx, runID, false)
	if err != nil {
		return JobRun{}, err
	}
	if err := syncOperationJobTx(ctx, tx, runID); err != nil {
		return JobRun{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return JobRun{}, fmt.Errorf("state: commit job run recompute: %w", err)
	}
	return run, nil
}

// queryJobRunRecompute updates counters from the task rows visible to q.
// preserveCancel keeps JobRunCancel's explicit terminal-status semantics
// while still using the same counter query as ordinary recomputation.
func queryJobRunRecompute(ctx context.Context, q pgxQueryRower, runID string, preserveCancel bool) (JobRun, error) {
	// CTE-first form: PG15 UPDATE...FROM with a subquery that
	// references the UPDATE target (r.id) inside the subquery's
	// WHERE clause errors with "invalid reference to FROM-clause
	// entry" — the FROM alias isn't in scope inside the inner
	// query. Materialising the task counts via a WITH keeps the
	// same logic and reads identically.
	row := q.QueryRow(ctx,
		`with counts as (
		   select
		     -- Timeout and OOM are failures, not customer cancellations.
		     sum(case when status = 'succeeded' then 1 else 0 end) as succ,
		     sum(case when status in ('failed','timeout','oom') then 1 else 0 end) as fail,
		     sum(case when status = 'cancelled' then 1 else 0 end) as canc,
		     sum(case when status = 'claimed' then 1 else 0 end) as running,
		     sum(case when status = 'queued' then 1 else 0 end) as queued_or_claimed
		   from job_tasks where run_id = $1::uuid
		 )
		 update job_runs r set
		   tasks_succeeded = coalesce((select succ from counts), 0),
		   tasks_failed    = coalesce((select fail from counts), 0),
		   tasks_cancelled = coalesce((select canc from counts), 0),
		   tasks_running   = coalesce((select running from counts), 0),
		   aggregate_status = case
		       when $2::boolean and r.aggregate_status in ('queued', 'running') then 'cancelled'
		       when $2::boolean then r.aggregate_status
		       when coalesce((select running from counts), 0) > 0 then 'running'
		       when coalesce((select queued_or_claimed from counts), 0) > 0 then 'running'
		       when coalesce((select canc from counts), 0) > 0
		            and coalesce((select fail from counts), 0) = 0
		            and r.dead_letter_count = 0 then 'cancelled'
		       when coalesce((select fail from counts), 0) > 0
		            and r.dead_letter_count = 0 then 'failed'
		       when r.dead_letter_count > 0 then 'dead_letter'
		       else 'succeeded'
		   end,
		   started_at = case
		       when r.started_at is null and ($2::boolean or (
		            coalesce((select running from counts), 0) +
		            coalesce((select queued_or_claimed from counts), 0) > 0
		            or r.aggregate_status in ('queued', 'running'))) then now()
		       else r.started_at
		   end,
		   finished_at = case
		       when $2::boolean and r.aggregate_status in ('queued', 'running') then now()
		       when not $2::boolean and coalesce((select queued_or_claimed from counts), 0) = 0
		            and coalesce((select running from counts), 0) = 0
		            and r.finished_at is null then now()
		       -- A retried task reopens a run a recompute had settled.
		       when not $2::boolean and coalesce((select queued_or_claimed from counts), 0) +
		            coalesce((select running from counts), 0) > 0 then null
		       else r.finished_at
		   end
		 where r.id = $1::uuid
		 returning `+jobRunSelectCols,
		runID, preserveCancel)
	return scanJobRun(row)
}

// JobRunCancel transitions every non-terminal task of the run to
// status='cancelled' and flips the run's aggregate_status to
// 'cancelled' (or stays 'cancelled' if it was already terminal).
//
// Idempotent: a re-call on an already-cancelled run is a no-op success.
// The UPDATE...RETURNING pattern makes this one round-trip on the
// run row; the task UPDATE is a second query but doesn't need a
// RETURNING because the caller doesn't need the task slice back.
func (s *PgStore) JobRunCancel(ctx context.Context, runID string) (JobRun, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return JobRun{}, fmt.Errorf("state: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if owned, err := sqlc.New().CustomerOperationJobOwned(ctx, tx, mustPgUUID(runID)); err != nil {
		return JobRun{}, err
	} else if owned {
		if _, _, err := lockOperationJobTx(ctx, tx, runID); err != nil {
			return JobRun{}, err
		}
	} //nolint:errcheck // no-op after Commit

	// 1. Cancel every non-terminal task. WHERE guards on
	//    status NOT IN (terminal set) make this idempotent.
	//
	//    CR-F / code-review #2 round-6: the previous shape flipped
	//    status='cancelled' but did NOT clear lease_token /
	//    lease_expires_at / last_lease_node. For the 20 (out of
	//    200) tasks that were already claimed+leased, the lease
	//    columns survived the cancel — the partial unique index
	//    job_tasks_lease_uniq held 20 stale entries, blocking
	//    lease-key reuse, and JobTaskFindStuck's status='claimed'
	//    gate never reaped them (status is now 'cancelled'). Fix:
	//    clear all three lease columns alongside the status flip so
	//    the row is fully released and the lease-key namespace is
	//    free for reuse.
	if _, err := tx.Exec(ctx,
		`update job_tasks
		    set status            = 'cancelled',
		        finished_at       = coalesce(finished_at, now()),
		        lease_token       = null,
		        lease_expires_at  = null,
		        last_lease_node   = null
		  where run_id = $1::uuid
		    and status in ('queued', 'claimed')`,
		runID,
	); err != nil {
		return JobRun{}, fmt.Errorf("state: cancel tasks for run %s: %w", runID, err)
	}

	// 2. Recompute the denormalised counters and aggregate status from
	//    the just-cancelled task rows in the same transaction. Keeping
	//    this query on tx makes the cancellation response agree with the
	//    task rows before the commit becomes visible to later reads.
	run, err := queryJobRunRecompute(ctx, tx, runID, true)
	if err != nil {
		return JobRun{}, err
	}

	if err := syncOperationJobTx(ctx, tx, runID); err != nil {
		return JobRun{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return JobRun{}, fmt.Errorf("state: commit job run cancel: %w", err)
	}
	return run, nil
}

// JobRunIncrementDeadLetter bumps dead_letter_count by 1 AND the
// paired tasks_failed by 1. The CHECK constraint
// `dead_letter_count <= tasks_failed` (00574) requires the two
// counters move together — a dead-lettered task is, by definition,
// a failed task that exhausted retries. Bumping both keeps the
// cross-field invariant intact; the recompute that follows reads
// the new totals.
func (s *PgStore) JobRunIncrementDeadLetter(ctx context.Context, runID string) error {
	tag, err := s.pool.Exec(ctx,
		`update job_runs set
		   dead_letter_count = dead_letter_count + 1,
		   tasks_failed      = tasks_failed + 1
		 where id = $1::uuid`,
		runID)
	if err != nil {
		return fmt.Errorf("state: increment dead letter for run %s: %w", runID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) JobRunReopenDeadLetter(ctx context.Context, runID string) error {
	tag, err := s.pool.Exec(ctx,
		`update job_runs set
		   dead_letter_count = greatest(dead_letter_count - 1, 0),
		   aggregate_status = 'running',
		   finished_at = null
		 where id = $1::uuid and dead_letter_count > 0`, runID)
	if err != nil {
		return fmt.Errorf("state: reopen dead-letter run %s: %w", runID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- job_tasks -------------------------------------------------------

// JobTaskClaimBatch returns up to `limit` queued candidates ordered by
// created_at ASC. SELECT FOR UPDATE SKIP LOCKED prevents overlap while this
// short transaction is open. After commit, CreateAndClaimJobInstance is the
// authoritative ownership race; it atomically attaches the winner and rolls
// back the losing instance insert without holding a DB lock across cold boot.
//
// Failure modes:
//   - mapErr-wrapped SQL errors on tx begin / commit.
func (s *PgStore) JobTaskClaimBatch(ctx context.Context, limit int) ([]JobTask, error) {
	return s.JobTaskClaimBatchForNode(ctx, "", limit)
}

// JobTaskClaimBatchForNode implements NodeScopedJobTaskClaimer.
func (s *PgStore) JobTaskClaimBatchForNode(ctx context.Context, nodeID string, limit int) ([]JobTask, error) {
	var node pgtype.UUID
	if nodeID != "" {
		if err := node.Scan(nodeID); err != nil {
			return nil, fmt.Errorf("state: claim tasks: node id: %w", err)
		}
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("state: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() //nolint:errcheck // no-op after Commit

	rows, err := tx.Query(ctx,
		`select `+jobTaskSelectColsQualified+` from job_tasks
		  join job_runs r on r.id = job_tasks.run_id
		  join jobs j on j.id = r.job_id
		  where job_tasks.status = 'queued'
		    and (r.exclusive_operation_id is null or exists (
		      select 1 from exclusive_work_operations o
		      where o.id = r.exclusive_operation_id and o.state = 'running'
		        and o.generation = r.exclusive_generation
		        and o.lease_expires_at > clock_timestamp()
		        and o.attempt_deadline > clock_timestamp()))
		    and (r.failure_policy = 'continue' or not exists (
		      select 1 from job_tasks failed
		      where failed.run_id = r.id and failed.status in ('failed','timeout','oom')
		        and (failed.work_decision->>'action' in ('fail_partition', 'dead_letter') OR
 ((failed.work_decision is null or failed.work_decision->>'action' = 'retry') and failed.attempt > coalesce(r.retry_max, j.retry_max)))))
		    and (job_tasks.next_attempt_at is null or job_tasks.next_attempt_at <= now())
		    and not exists (
		      -- ADR-20261018210500: a queued customer Operation waits for apid's releaser.
		      select 1 from customer_operations o join customer_operation_queue q on q.operation_id = o.id
		      where o.job_run_id = job_tasks.run_id)
			and (r.execution_class = 'standard' or
			         (r.eligible_at <= now() and r.latest_start_at > now()))
		    and (r.start_deadline_at is null or r.start_deadline_at >= now() or exists (
		      select 1 from job_tasks started where started.run_id = r.id and started.started_at is not null))
		    and j.image_materialization_status = 'ready'
		    and j.image_storage_key is not null
		    and ($2::uuid is null or not exists (
		      select 1 from app_environment_workload_intents w join apps a on a.id = w.app_id
		      where w.job_id = j.id and a.node_id is not null and a.node_id <> $2::uuid))
		  order by case when r.execution_class = 'standard' then 0 else 1 end,
		           job_tasks.created_at asc
		  limit $1
		  for update skip locked`,
		limit, node)
	if err != nil {
		return nil, fmt.Errorf("state: claim tasks: %w", err)
	}
	tasks, err := scanJobTasks(rows)
	rows.Close()
	if err != nil {
		return nil, fmt.Errorf("state: scan claimed tasks: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("state: commit claim tasks: %w", err)
	}
	native, err := sqlc.New().QueuedCustomerOperationJobTasks(ctx, s.pool, sqlc.QueuedCustomerOperationJobTasksParams{NodeID: node, PageLimit: int32(limit)})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, task := range tasks {
		seen[task.RunID] = true
	}
	for _, row := range native {
		if !seen[pgUUIDString(row.RunID)] {
			tasks = append(tasks, operationJobTaskFromSQL(row))
		}
	}
	sort.SliceStable(tasks, func(i, j int) bool { return tasks[i].CreatedAt.Before(tasks[j].CreatedAt) })
	if limit > 0 && len(tasks) > limit {
		tasks = tasks[:limit]
	}
	return tasks, nil
}

func (s *PgStore) JobTaskExpireUnstarted(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := s.pool.Query(ctx, `with picked as (
		select t.run_id, t.task_index from job_tasks t
		join job_runs r on r.id = t.run_id
		where t.status = 'queued' and (
		  (r.execution_class = 'flexible' and r.latest_start_at <= $1)
		  or (r.start_deadline_at < $1 and not exists (
		    select 1 from job_tasks started where started.run_id = r.id and started.started_at is not null))
		)
		order by coalesce(r.latest_start_at, r.start_deadline_at), t.run_id, t.task_index
		limit 1000 for update of t skip locked
	)
	update job_tasks t set status = 'cancelled', error_class = 'cancelled',
		error_message = case when exists (
		  select 1 from job_runs r where r.id = t.run_id and r.start_deadline_at < $1
		    and not exists (select 1 from job_tasks started where started.run_id = r.id and started.started_at is not null)
		) then 'scheduled start deadline expired before first task start'
		else 'flexible start window expired before admission' end, finished_at = $1
	from picked p where t.run_id = p.run_id and t.task_index = p.task_index
	returning t.run_id::text`, now.UTC())
	if err != nil {
		return nil, fmt.Errorf("state: expire flexible tasks: %w", err)
	}
	defer rows.Close()
	seen := make(map[string]struct{})
	var runIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("state: scan expired flexible task: %w", err)
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			runIDs = append(runIDs, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("state: read expired flexible tasks: %w", err)
	}
	return runIDs, nil
}

// JobTaskMarkClaimed transitions a single task from queued to
// claimed AND stamps the lease columns. Called by schedd after
// WakeJob mints the microVM instance.
//
// Returns ErrNotFound when (run_id, task_index) does not resolve OR
// when the task is no longer status='queued' (parallel dispatcher
// claimed it first; lost the race).
func (s *PgStore) JobTaskMarkClaimed(ctx context.Context, runID string, taskIndex int, instanceID, leaseToken string, leaseExpiresAt time.Time, nodeID string) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("state: begin mark job task claimed: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() //nolint:errcheck // no-op after commit
	if err := lockJobRunExclusiveOwner(ctx, tx, runID); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx,
		`update job_tasks set
		   status            = 'claimed',
		   instance_id       = $2::uuid,
		   lease_token       = $3::uuid,
		   lease_expires_at  = $4,
		   last_lease_node   = $5,
		   started_at        = coalesce(started_at, now())
		 where run_id = $1::uuid and task_index = $6 and status = 'queued'`,
		runID, instanceID, leaseToken, leaseExpiresAt.UTC(), nodeID, taskIndex)
	if err != nil {
		return fmt.Errorf("state: mark task (%s, %d) claimed: %w", runID, taskIndex, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err := syncOperationJobTx(ctx, tx, runID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("state: commit mark job task claimed: %w", err)
	}
	return nil
}

// lockJobRunExclusiveOwner serializes a JobRun task transition with operation
// replacement. Every task row carries an immutable operation generation, but
// checking it with EXISTS alone leaves a race with a concurrent generation
// change. Holding the operation row lock through commit makes the task write
// linearize before or after replacement.
func lockJobRunExclusiveOwner(ctx context.Context, tx pgx.Tx, runID string) error {
	if err := guardOperationJobTx(ctx, tx, runID); err != nil {
		return err
	}
	var operationID string
	var generation int64
	if err := tx.QueryRow(ctx, `select coalesce(exclusive_operation_id::text, ''), coalesce(exclusive_generation, 0)
		from job_runs where id = $1::uuid`, runID).Scan(&operationID, &generation); err != nil {
		return mapErr(err)
	}
	if operationID == "" {
		return nil
	}
	var owned string
	if err := tx.QueryRow(ctx, `select id::text from exclusive_work_operations
		where id = $1::uuid and state = 'running' and generation = $2
		  and lease_expires_at > clock_timestamp()
		  and attempt_deadline > clock_timestamp()
		for update`, operationID, generation).Scan(&owned); err != nil {
		return mapErr(err)
	}
	return nil
}

// CreateAndClaimJobInstance makes capacity checking, instance creation and
// queued-task ownership one PostgreSQL transaction. An account row lock
// serializes claims across schedd replicas before counting live instances;
// the run parallelism is checked in the same transaction. The instance FK is
// satisfied before job_tasks is updated, while a lost queued->claimed race
// rolls the insert back instead of leaving an unbound billable row.
func (s *PgStore) CreateAndClaimJobInstance(ctx context.Context, instanceID, jobID, runID string, taskIndex int, instanceState string, ramMB int, computeNodeID, wakeID, leaseToken string, leaseExpiresAt time.Time, leaseOwnerNodeID string) (Instance, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Instance{}, fmt.Errorf("state: begin create-and-claim job instance: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() //nolint:errcheck // no-op after commit
	if err := lockJobRunExclusiveOwner(ctx, tx, runID); err != nil {
		return Instance{}, fmt.Errorf("state: lock exclusive owner for job run %s: %w", runID, err)
	}
	if IsLive(instanceState) {
		if err := checkNodeAdmissionDB(ctx, tx, computeNodeID); err != nil {
			return Instance{}, err
		}
	}

	var accountID, planName string
	var runParallelism int
	if err := tx.QueryRow(ctx,
		`select a.id::text, a.plan::text, r.parallelism
		   from job_runs r
		   join jobs j on j.id = r.job_id and j.account_id = r.account_id
		   join accounts a on a.id = r.account_id
		  where r.id = $1::uuid and j.id = $2::uuid
		    and (r.exclusive_operation_id is null or exists (
		      select 1 from exclusive_work_operations o
		      where o.id = r.exclusive_operation_id and o.state = 'running'
		        and o.generation = r.exclusive_generation
		        and o.lease_expires_at > clock_timestamp()
		        and o.attempt_deadline > clock_timestamp()))
		    and (r.failure_policy = 'continue' or not exists (
		      select 1 from job_tasks failed
		      where failed.run_id = r.id and failed.status in ('failed','timeout','oom')
		        and (failed.work_decision->>'action' in ('fail_partition', 'dead_letter') OR
 ((failed.work_decision is null or failed.work_decision->>'action' = 'retry') and failed.attempt > coalesce(r.retry_max, j.retry_max)))))
		    and (r.execution_class = 'standard' or
		         (r.eligible_at <= now() and r.latest_start_at > now()))
		    and (r.start_deadline_at is null or r.start_deadline_at >= now() or exists (
		      select 1 from job_tasks started where started.run_id = r.id and started.started_at is not null))
		  for update of a`,
		runID, jobID,
	).Scan(&accountID, &planName, &runParallelism); err != nil {
		return Instance{}, fmt.Errorf("state: lock account for job claim (run=%s): %w", runID, mapErr(err))
	}
	accountCap := jobLiveConcurrencyCap(api.Plan(planName))
	var live int
	if err := tx.QueryRow(ctx,
		`select count(*) from instances i
		   join jobs j on j.id = i.job_id
		  where j.account_id = $1::uuid and i.kind = 'job_task'
		    and i.state in ('waking', 'cold_booting', 'running')`,
		accountID,
	).Scan(&live); err != nil {
		return Instance{}, fmt.Errorf("state: count live job instances for account %s: %w", accountID, err)
	}
	if live >= accountCap {
		return Instance{}, &JobQuotaError{Scope: JobQuotaScopeConcurrent, Limit: accountCap, Observed: live + 1}
	}
	runCap := runParallelism
	var claimed int
	if err := tx.QueryRow(ctx,
		`select count(*) from job_tasks where run_id = $1::uuid and status = 'claimed'`,
		runID,
	).Scan(&claimed); err != nil {
		return Instance{}, fmt.Errorf("state: count claimed job tasks for run %s: %w", runID, err)
	}
	if claimed >= runCap {
		return Instance{}, &JobQuotaError{Scope: JobQuotaScopeParallelism, Limit: runCap, Observed: claimed + 1}
	}

	row := tx.QueryRow(ctx,
		`insert into instances (id, app_id, deployment_id, job_id, kind, state, ram_mb, node_id, wake_id, started_at, mode)
		 values ($1::uuid, null, null, $2::uuid, 'job_task', $3, $4, $5::uuid,
		         case when $6::text = '' then gen_random_uuid() else ($6::text)::uuid end, now(), 'job')
		 returning id, coalesce(app_id::text, ''), coalesce(deployment_id::text, ''), state, coalesce(netns,''), coalesce(guest_uid,0),
		           coalesce(host(host_ip),''), ram_mb, started_at, last_request_at, parked_at, node_id, wake_id, framework_ready_at, tail_count, mode, request_count`,
		instanceID, jobID, instanceState, ramMB, computeNodeID, wakeID)
	inst, err := scanInstanceCols(row.Scan)
	if err != nil {
		return Instance{}, fmt.Errorf("state: create job instance for atomic claim (instance=%s run=%s task=%d): %w", instanceID, runID, taskIndex, err)
	}

	tag, err := tx.Exec(ctx,
		`update job_tasks set
		   status = 'claimed', instance_id = $3::uuid,
		   lease_token = $4, lease_expires_at = $5,
		   last_lease_node = $6,
		   started_at = coalesce(started_at, now())
		 where run_id = $1::uuid and task_index = $2 and status = 'queued'`,
		runID, taskIndex, instanceID, leaseToken, leaseExpiresAt.UTC(), leaseOwnerNodeID)
	if err != nil {
		return Instance{}, fmt.Errorf("state: claim task for job instance (%s, %d): %w", runID, taskIndex, err)
	}
	if tag.RowsAffected() == 0 {
		return Instance{}, ErrNotFound
	}
	if err := syncOperationJobTx(ctx, tx, runID); err != nil {
		return Instance{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Instance{}, fmt.Errorf("state: commit create-and-claim job instance: %w", err)
	}
	inst.Kind = "job_task"
	inst.JobID = jobID
	inst.JobRunID = runID
	inst.JobTaskIndex = taskIndex
	return inst, nil
}

// JobTaskMarkTerminal transitions a single task to a terminal status
// AND stamps exit_code + error_class + error_message + finished_at.
//
// Returns ErrNotFound when (run_id, task_index) does not resolve OR
// when the task is already terminal (the WHERE clause gates on
// status IN ('queued','claimed')).
func (s *PgStore) JobTaskMarkTerminal(ctx context.Context, runID string, taskIndex int, status string, exitCode int, errorClass, errorMessage string, finishedAt time.Time) error {
	return s.jobTaskMarkTerminal(ctx, runID, taskIndex, "", "", false, status, exitCode, errorClass, errorMessage, "", false, false, finishedAt, nil)
}

// JobTaskMarkTerminalWithLogs settles a task and persists its retained output
// in the same UPDATE. The log write is deliberately limited to the guest exit
// path; reapers continue using JobTaskMarkTerminal and preserve empty output.
func (s *PgStore) JobTaskMarkTerminalWithLogs(ctx context.Context, runID string, taskIndex int, status string, exitCode int, errorClass, errorMessage, logContent string, logTruncated bool, finishedAt time.Time) error {
	return s.jobTaskMarkTerminal(ctx, runID, taskIndex, "", "", false, status, exitCode, errorClass, errorMessage, logContent, logTruncated, true, finishedAt, nil)
}

func (s *PgStore) JobTaskCompleteClaimedWithLogs(ctx context.Context, runID string, taskIndex int, instanceID, leaseToken, status string, exitCode int, errorClass, errorMessage, logContent string, logTruncated bool, finishedAt time.Time, outputManifest ...json.RawMessage) error {
	var output json.RawMessage
	if len(outputManifest) > 0 {
		output = outputManifest[0]
	}
	return s.jobTaskMarkTerminal(ctx, runID, taskIndex, instanceID, leaseToken, true, status, exitCode, errorClass, errorMessage, logContent, logTruncated, true, finishedAt, output)
}

func (s *PgStore) jobTaskMarkTerminal(ctx context.Context, runID string, taskIndex int, expectedInstanceID, expectedLeaseToken string, requireClaim bool, status string, exitCode int, errorClass, errorMessage, logContent string, logTruncated, persistLogs bool, finishedAt time.Time, outputManifest json.RawMessage, completions ...JobTaskCompletion) error {
	var decision *workpolicy.Decision
	var outcomeCode string
	if len(completions) > 0 {
		decision = completions[0].Decision
		outcomeCode = completions[0].OutcomeCode
	}
	if len(outputManifest) > 0 {
		if status != "succeeded" {
			return fmt.Errorf("state: output manifest requires successful task")
		}
		if _, err := jobresult.Validate(outputManifest); err != nil {
			return fmt.Errorf("state: invalid output manifest: %w", err)
		}
	}
	// nullify error_class / error_message when the caller passes
	// the empty string — the CHECK constraint on error_class has a
	// closed vocabulary and "" isn't in it.
	var errorClassArg any
	if errorClass != "" {
		errorClassArg = errorClass
	}
	var errorMessageArg any
	if errorMessage != "" {
		errorMessageArg = errorMessage
	}
	var expectedInstanceArg any
	var expectedLeaseArg any
	var outputArg any
	if len(outputManifest) > 0 {
		outputArg = []byte(outputManifest)
	}
	if requireClaim {
		expectedInstanceArg = expectedInstanceID
		expectedLeaseArg = expectedLeaseToken
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("state: begin mark job task terminal: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() //nolint:errcheck // no-op after commit
	if err := lockJobRunExclusiveOwner(ctx, tx, runID); err != nil {
		return err
	}
	if owned, err := sqlc.New().CustomerOperationJobOwned(ctx, tx, mustPgUUID(runID)); err != nil {
		return err
	} else if owned {
		op, task, err := lockOperationJobTx(ctx, tx, runID)
		if err != nil {
			return err
		}
		if !requireClaim || task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.After(time.Now()) || !operationJobDeadline(op, task).After(time.Now()) {
			return ErrOperationStaleAttempt
		}
	}
	tag, err := tx.Exec(ctx,
		`update job_tasks set
		   status        = $2,
		   exit_code     = $3,
		   error_class   = $4,
		   error_message = $5,
		   finished_at   = $6,
		   log_content   = case when $8 then $9 else log_content end,
		   log_truncated = case when $8 then $10 else log_truncated end,
		   output_manifest = $14::jsonb,
 work_decision = $15::jsonb,
 outcome_code = $16,
		   lease_token   = null,
		   lease_expires_at = null
		 where run_id = $1::uuid and task_index = $7
		   and status in ('queued', 'claimed')
		   and (not $11::boolean or (status = 'claimed'
		        and instance_id = $12::uuid and lease_token = $13))
		   and exists (select 1 from job_runs r where r.id = job_tasks.run_id
		     and (r.exclusive_operation_id is null or exists (
		       select 1 from exclusive_work_operations o
		       where o.id = r.exclusive_operation_id and o.state = 'running'
		         and o.generation = r.exclusive_generation
		         and o.lease_expires_at > clock_timestamp()
		         and o.attempt_deadline > clock_timestamp())))`,
		runID, status, exitCode, errorClassArg, errorMessageArg, finishedAt.UTC(), taskIndex,
		persistLogs, logContent, logTruncated, requireClaim, expectedInstanceArg, expectedLeaseArg, outputArg, policyJSON(decision), outcomeCode)
	if err != nil {
		return fmt.Errorf("state: mark task (%s, %d) terminal: %w", runID, taskIndex, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err := syncOperationJobTx(ctx, tx, runID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("state: commit mark job task terminal: %w", err)
	}
	return nil
}

// JobTaskRetry reverses a failed/timeout/oom/cancelled transition back to
// queued and stamps next_attempt_at with the per-attempt backoff.
// The task's attempt counter is incremented and the prior instance_id
// + lease columns are cleared so the next dispatch mints a fresh
// microVM.
//
// Returns ErrNotFound when (run_id, task_index) does not resolve.
func (s *PgStore) JobTaskRetry(ctx context.Context, runID string, taskIndex int, nextAttemptAt time.Time) error {
	if blocked, err := s.ciJobRetryBlocked(ctx, runID); err != nil || blocked {
		if err == nil {
			err = ErrConflict
		}
		return err
	}
	if owned, err := sqlc.New().CustomerOperationJobOwned(ctx, s.pool, mustPgUUID(runID)); err != nil || owned {
		if err == nil {
			err = ErrConflict
		}
		return err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("state: begin retry job task: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() //nolint:errcheck // no-op after commit
	if err := lockJobRunExclusiveOwner(ctx, tx, runID); err != nil {
		return err
	}
	// ADR-1330: a retry would run the command again with no client attached.
	var interactive bool
	if err := tx.QueryRow(ctx, `select exists(select 1 from job_run_attach_sessions where run_id = $1::uuid)`,
		runID).Scan(&interactive); err != nil {
		return fmt.Errorf("state: retry task (%s, %d): %w", runID, taskIndex, err)
	}
	if interactive {
		return ErrConflict
	}
	tag, err := tx.Exec(ctx,
		`update job_tasks set
		   status            = 'queued',
		   attempt           = attempt + 1,
		   instance_id       = null,
		   next_attempt_at   = $3,
		   started_at        = null,
		   finished_at       = null,
		   error_class       = null,
		   error_message     = null,
		   exit_code         = null,
		   log_content      = '',
		   log_truncated    = false,
		   output_manifest = null,
 work_decision = null,
 outcome_code = '',
		   lease_token       = null,
		   lease_expires_at  = null,
		   last_lease_node   = null
		 where run_id = $1::uuid and task_index = $2
		   and status in ('failed', 'timeout', 'oom', 'cancelled')
 and (work_decision is null or work_decision->>'action' = 'retry')
		   and exists (select 1 from job_runs r join jobs j on j.id = r.job_id
			               where r.id = $1::uuid
		               and (r.exclusive_operation_id is null or exists (
		                 select 1 from exclusive_work_operations o
		                 where o.id = r.exclusive_operation_id and o.state = 'running'
		                   and o.generation = r.exclusive_generation
		                   and o.lease_expires_at > clock_timestamp()
		                   and o.attempt_deadline > clock_timestamp()))
		               and (r.image_storage_key_snapshot is null
		               or (j.image_materialization_status = 'ready'
		                   and j.image_storage_key = r.image_storage_key_snapshot)))`,
		runID, taskIndex, nextAttemptAt.UTC())
	if err != nil {
		return fmt.Errorf("state: retry task (%s, %d): %w", runID, taskIndex, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	// Reopen the run with the task. A sibling task's recompute while this one
	// was failed settled the run as failed, and `job wait` exited before the
	// retry ran (PulseWatch F7).
	if _, err := queryJobRunRecompute(ctx, tx, runID, false); err != nil {
		return fmt.Errorf("state: reopen run after retrying task (%s, %d): %w", runID, taskIndex, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("state: commit retry job task: %w", err)
	}
	return nil
}

// JobTaskFailBoot is one fenced transition for a claimed, pre-execution boot
// failure. A failed transport RPC must not produce an unlimited series of VMs
// while the task remains at attempt 1, and a late boot failure must not touch
// a replacement attempt or a task already settled by exit/cancellation.
func (s *PgStore) JobTaskFailBoot(ctx context.Context, runID string, taskIndex int, instanceID, leaseToken string, retryMax int, nextAttemptAt time.Time, errorMessage string) (bool, error) {
	if owned, err := s.ciJobRetryBlocked(ctx, runID); err != nil {
		return false, err
	} else if owned {
		retryMax = 0
	}
	if owned, err := sqlc.New().CustomerOperationJobOwned(ctx, s.pool, mustPgUUID(runID)); err != nil {
		return false, err
	} else if owned {
		retryMax = 0
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, fmt.Errorf("state: begin fail boot job task: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() //nolint:errcheck // no-op after commit
	if err := lockJobRunExclusiveOwner(ctx, tx, runID); err != nil {
		return false, err
	}
	var retryScheduled bool
	err = tx.QueryRow(ctx,
		`update job_tasks set
		   status           = case when attempt <= $5 then 'queued' else 'failed' end,
		   attempt          = case when attempt <= $5 then attempt + 1 else attempt end,
		   instance_id      = case when attempt <= $5 then null else instance_id end,
		   next_attempt_at  = case when attempt <= $5 then $6::timestamptz else null end,
		   started_at       = case when attempt <= $5 then null else started_at end,
		   finished_at      = case when attempt <= $5 then null else now() end,
		   exit_code        = case when attempt <= $5 then null else 1 end,
		   error_class      = 'infra',
		   error_message    = $7,
		   lease_token      = null,
		   lease_expires_at = null,
		   last_lease_node  = null
		 where run_id = $1::uuid and task_index = $2
		   and status = 'claimed' and instance_id = $3::uuid and lease_token = $4
		   and exists (select 1 from job_runs r where r.id = job_tasks.run_id
		     and (r.exclusive_operation_id is null or exists (
		       select 1 from exclusive_work_operations o
		       where o.id = r.exclusive_operation_id and o.state = 'running'
		         and o.generation = r.exclusive_generation
		         and o.lease_expires_at > clock_timestamp()
		         and o.attempt_deadline > clock_timestamp())))
		 returning status = 'queued'`,
		runID, taskIndex, instanceID, leaseToken, retryMax, nextAttemptAt.UTC(), errorMessage).Scan(&retryScheduled)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("state: fail boot for job task (%s, %d): %w", runID, taskIndex, err)
	}
	if err := syncOperationJobTx(ctx, tx, runID); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("state: commit fail boot job task: %w", err)
	}
	return retryScheduled, nil
}

// JobTaskDeferQueued only moves the due time of the same eligible queued
// attempt. A concurrent claim or a newer retry cannot lose its lease/backoff.
func (s *PgStore) JobTaskDeferQueued(ctx context.Context, runID string, taskIndex, expectedAttempt int, nextAttemptAt time.Time) error {
	tag, err := s.pool.Exec(ctx,
		`update job_tasks set next_attempt_at = $4
		 where run_id = $1::uuid and task_index = $2 and attempt = $3
		   and status = 'queued' and instance_id is null and lease_token is null
		   and (next_attempt_at is null or next_attempt_at <= now())`,
		runID, taskIndex, expectedAttempt, nextAttemptAt.UTC())
	if err != nil {
		return fmt.Errorf("state: defer queued job task (%s, %d): %w", runID, taskIndex, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// JobTaskRequeue reverses a CLAIMED-but-not-executed task back to
// queued WITHOUT incrementing attempt. Mirrors JobTaskRetry's
// column-reset contract (clears instance_id + lease columns +
// started_at) but preserves the attempt counter — the customer's
// retry budget is not consumed by transient dispatch-side failures
// (admission denied, run-lookup race, per-account quota at cap).
// Claimed vmmd boot failures use JobTaskFailBoot instead.
func (s *PgStore) JobTaskRequeue(ctx context.Context, runID string, taskIndex int, nextAttemptAt time.Time) error {
	if owned, err := sqlc.New().CustomerOperationJobOwned(ctx, s.pool, mustPgUUID(runID)); err != nil || owned {
		if err == nil {
			err = ErrConflict
		}
		return err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("state: begin requeue job task: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() //nolint:errcheck // no-op after commit
	if err := lockJobRunExclusiveOwner(ctx, tx, runID); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx,
		`update job_tasks set
		   status            = 'queued',
		   instance_id       = null,
		   next_attempt_at   = $3,
		   started_at        = null,
		   lease_token       = null,
		   lease_expires_at  = null,
		   last_lease_node   = null
		 where run_id = $1::uuid and task_index = $2
		   and status in ('queued','claimed')
		   and exists (select 1 from job_runs r where r.id = job_tasks.run_id
		     and (r.exclusive_operation_id is null or exists (
		       select 1 from exclusive_work_operations o
		       where o.id = r.exclusive_operation_id and o.state = 'running'
		         and o.generation = r.exclusive_generation
		         and o.lease_expires_at > clock_timestamp()
		         and o.attempt_deadline > clock_timestamp())))`,
		runID, taskIndex, nextAttemptAt.UTC())
	if err != nil {
		return fmt.Errorf("state: requeue task (%s, %d): %w", runID, taskIndex, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("state: commit requeue job task: %w", err)
	}
	return nil
}

// JobTaskCancel transitions a single task to status='cancelled'.
// Idempotent on tasks already terminal.
//
// Returns ErrNotFound when (run_id, task_index) does not resolve.
func (s *PgStore) JobTaskCancel(ctx context.Context, runID string, taskIndex int) error {
	if owned, err := sqlc.New().CustomerOperationJobOwned(ctx, s.pool, mustPgUUID(runID)); err != nil {
		return err
	} else if owned {
		return s.cancelOperationJobTask(ctx, runID, taskIndex)
	}
	tag, err := s.pool.Exec(ctx,
		`update job_tasks set
		   status = 'cancelled',
		   finished_at = coalesce(finished_at, now())
		 where run_id = $1::uuid and task_index = $2
		   and status in ('queued', 'claimed')`,
		runID, taskIndex)
	if err != nil {
		return fmt.Errorf("state: cancel task (%s, %d): %w", runID, taskIndex, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// JobTaskFindStuck returns claimed tasks whose lease_expires_at is
// older than now()-ttl. The interval is computed in Go (passed as
// $1 seconds) because pgx can't bind a time.Duration directly.
func (s *PgStore) JobTaskFindStuck(ctx context.Context, ttl time.Duration) ([]JobTask, error) {
	ttlSecs := int64(ttl / time.Second)
	if ttlSecs < 1 {
		ttlSecs = 1
	}
	rows, err := s.pool.Query(ctx,
		`select `+jobTaskSelectCols+` from job_tasks
		  where status = 'claimed'
		    and lease_expires_at is not null
		    and lease_expires_at < now() - make_interval(secs => $1)
		  order by lease_expires_at asc`,
		ttlSecs)
	if err != nil {
		return nil, fmt.Errorf("state: find stuck tasks: %w", err)
	}
	defer rows.Close()
	return scanJobTasks(rows)
}

// JobTaskListClaimedLive returns claimed tasks whose lease is still live and
// that have an instance, oldest start first. A restarted schedd re-arms exit
// supervision for these: vmmd keeps their leases fresh, so the stuck-task
// reaper never sees them.
func (s *PgStore) JobTaskListClaimedLive(ctx context.Context, limit int) ([]JobTask, error) {
	if limit <= 0 {
		limit = 64
	}
	rows, err := s.pool.Query(ctx,
		`select `+jobTaskSelectCols+` from job_tasks
		  where status = 'claimed'
		    and lease_token is not null
		    and instance_id is not null
		    and lease_expires_at is not null
		    and lease_expires_at >= now()
		  order by started_at asc nulls last, run_id, task_index
		  limit $1`,
		limit)
	if err != nil {
		return nil, fmt.Errorf("state: list live claimed tasks: %w", err)
	}
	defer rows.Close()
	return scanJobTasks(rows)
}

// JobTaskReapClaimed is a fenced, atomic retry/dead-letter transition.
// Expiry is checked again so a heartbeat after JobTaskFindStuck wins safely.
func (s *PgStore) JobTaskReapClaimed(ctx context.Context, runID string, taskIndex int, leaseToken string, cutoff time.Time, retryMax int, nextAttemptAt time.Time) (bool, error) {
	if owned, err := s.ciJobRetryBlocked(ctx, runID); err != nil {
		return false, err
	} else if owned {
		retryMax = 0
	}
	if owned, err := sqlc.New().CustomerOperationJobOwned(ctx, s.pool, mustPgUUID(runID)); err != nil {
		return false, err
	} else if owned {
		retryMax = 0
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var rulesJSON []byte
	if err := tx.QueryRow(ctx, `select failure_rules from job_runs where id = $1::uuid for update`, runID).Scan(&rulesJSON); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrNotFound
		}
		return false, fmt.Errorf("state: load failure rules for reaped job run %s: %w", runID, err)
	}
	var rules *workpolicy.FailureRules
	if len(rulesJSON) > 0 {
		var decoded workpolicy.FailureRules
		if err := json.Unmarshal(rulesJSON, &decoded); err != nil {
			return false, fmt.Errorf("state: decode failure rules for reaped job run %s: %w", runID, err)
		}
		rules = &decoded
	}
	var decision *workpolicy.Decision
	if rules != nil {
		evaluated := workpolicy.Evaluate(rules, workpolicy.Evidence{Uncertain: true})
		decision = &evaluated
	}
	decisionJSON := policyJSON(decision)
	var errorClassArg, errorMessageArg any
	if decision != nil {
		errorClassArg = "uncertain"
		errorMessageArg = "completion receipt missing; the partition outcome is uncertain"
	}
	// On the legacy path, keep the queued task projection clean; the attempt
	// journal gets its historical infrastructure classification from the trigger.
	if err := lockJobRunExclusiveOwner(ctx, tx, runID); err != nil {
		return false, err
	}
	var retryScheduled bool
	err = tx.QueryRow(ctx, `update job_tasks set
	      status = case when attempt <= $5 and ($7::jsonb is null or $8::boolean) then 'queued' else 'timeout' end,
	      attempt = case when attempt <= $5 and ($7::jsonb is null or $8::boolean) then attempt + 1 else attempt end,
	      instance_id = case when attempt <= $5 and ($7::jsonb is null or $8::boolean) then null else instance_id end,
	      next_attempt_at = case when attempt <= $5 and ($7::jsonb is null or $8::boolean) then $6::timestamptz else null end,
	      started_at = case when attempt <= $5 and ($7::jsonb is null or $8::boolean) then null else started_at end,
	      finished_at = case when attempt <= $5 and ($7::jsonb is null or $8::boolean) then null else now() end,
	      exit_code = case when attempt <= $5 and ($7::jsonb is null or $8::boolean) then null else 124 end,
	      error_class = case when attempt <= $5 and ($7::jsonb is null or $8::boolean) then $9 else coalesce($9, 'infra') end,
	      error_message = case when attempt <= $5 and ($7::jsonb is null or $8::boolean) then $10 else coalesce($10, 'reaper reclaimed stale lease') end,
	      work_decision = $7::jsonb,
	      log_content = case when attempt <= $5 and ($7::jsonb is null or $8::boolean) then '' else log_content end,
	      log_truncated = case when attempt <= $5 and ($7::jsonb is null or $8::boolean) then false else log_truncated end,
	      lease_token = null, lease_expires_at = null, last_lease_node = null
	    where run_id = $1::uuid and task_index = $2 and status = 'claimed'
	      and lease_token = $3 and lease_expires_at < $4::timestamptz
	    returning status = 'queued'`,
		runID, taskIndex, leaseToken, cutoff.UTC(), retryMax, nextAttemptAt.UTC(), decisionJSON,
		decision != nil && decision.Action == "retry", errorClassArg, errorMessageArg).Scan(&retryScheduled)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("state: reap job task (%s, %d): %w", runID, taskIndex, err)
	}
	if retryScheduled && decision != nil {
		if _, err := tx.Exec(ctx, `update job_tasks set error_class = null, error_message = null, work_decision = null, outcome_code = '', exit_code = null where run_id = $1::uuid and task_index = $2 and status = 'queued'`, runID, taskIndex); err != nil {
			return false, fmt.Errorf("state: clear retry projection for job task (%s, %d): %w", runID, taskIndex, err)
		}
	}
	// Recompute the denormalized counters before incrementing dead letter:
	// job_runs enforces dead_letter_count <= tasks_failed and total <= tasks.
	if _, err := queryJobRunRecompute(ctx, tx, runID, false); err != nil {
		return false, err
	}
	if !retryScheduled {
		if _, err := tx.Exec(ctx, `update job_runs set dead_letter_count = dead_letter_count + 1 where id = $1::uuid`, runID); err != nil {
			return false, err
		}
		if _, err := queryJobRunRecompute(ctx, tx, runID, false); err != nil {
			return false, err
		}
	}
	if err := syncOperationJobTx(ctx, tx, runID); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return retryScheduled, nil
}

// JobTaskGet returns ErrNotFound when (run_id, task_index) does not
// resolve.
func (s *PgStore) JobTaskGet(ctx context.Context, runID string, taskIndex int) (JobTask, error) {
	row := s.pool.QueryRow(ctx,
		`select `+jobTaskSelectCols+` from job_tasks
		  where run_id = $1::uuid and task_index = $2`,
		runID, taskIndex)
	return scanJobTask(row)
}

// JobTaskList paginates the per-run task slice (job_tasks_run_idx).
func (s *PgStore) JobTaskList(ctx context.Context, runID string, limit, offset int) ([]JobTask, error) {
	rows, err := s.pool.Query(ctx,
		`select `+jobTaskSelectCols+` from job_tasks
		  where run_id = $1::uuid
		  order by task_index
		  limit $2 offset $3`,
		runID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("state: list tasks for run %s: %w", runID, err)
	}
	defer rows.Close()
	return scanJobTasks(rows)
}

func (s *PgStore) JobTaskAttemptList(ctx context.Context, runID string, taskIndex, limit, offset int) ([]JobTaskAttempt, error) {
	rows, err := s.pool.Query(ctx, `select a.run_id, a.task_index, a.attempt,
		coalesce(t.input_id, ''), coalesce(t.input_ref, ''), a.status,
		a.instance_id, a.error_class, a.error_message, a.exit_code,
		a.started_at, a.finished_at, a.log_content, a.log_truncated,
		a.output_manifest, a.work_decision, a.outcome_code
		from job_task_attempts a join job_tasks t
		  on t.run_id = a.run_id and t.task_index = a.task_index
		where a.run_id = $1::uuid and a.task_index = $2
		order by a.attempt limit $3 offset $4`, runID, taskIndex, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("state: list attempts for task (%s, %d): %w", runID, taskIndex, err)
	}
	defer rows.Close()
	var attempts []JobTaskAttempt
	for rows.Next() {
		var a JobTaskAttempt
		var output []byte
		if err := rows.Scan(&a.RunID, &a.TaskIndex, &a.Attempt,
			&a.InputID, &a.InputRef, &a.Status, &a.InstanceID,
			&a.ErrorClass, &a.ErrorMessage, &a.ExitCode, &a.StartedAt,
			&a.FinishedAt, &a.LogContent, &a.LogTruncated, &output, &a.WorkDecision, &a.OutcomeCode); err != nil {
			return nil, fmt.Errorf("state: scan task attempt: %w", err)
		}
		a.OutputManifest = append(json.RawMessage(nil), output...)
		attempts = append(attempts, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("state: read task attempts: %w", err)
	}
	return attempts, nil
}

// ListJobInstances returns every kind='job_task' instance for the
// meterd sampler. Uses instances_job_active_idx
// (migrations/00540_job_id_on_delete_restrict.sql) — a partial
// index on (job_id) WHERE kind='job_task' AND state IN
// ('waking','cold_booting','running') — so the sampler is O(active job
// instances), not O(total instances).
//
// Called once per minute from cmd/meterd/main.go's SampleJobsAndRoll
// goroutine; bounded by the partial index on the small active
// subset (terminal job rows are excluded by the index
// predicate). No transaction needed — a single SELECT on a
// hot-index-friendly predicate.
//
// State filter mirrors the memstore path's live-state guard; terminal
// rows are retained for audit but must not be billed or sampled.
//
// Scans only the four columns the sampler reads (id, state,
// ram_mb, job_id) directly into a partial Instance rather than
// running the full scanInstanceCols helper. The sampler uses
// just these four plus a separate JobGetByID lookup for
// account_id; the additional Instance columns are wasted
// bandwidth on a hot 1m ticker.
func (s *PgStore) ListJobInstances(ctx context.Context) ([]Instance, error) {
	rows, err := s.pool.Query(ctx,
		`select id, state, ram_mb, job_id from instances
		  where kind = 'job_task'::text
		    and state in ('waking', 'cold_booting', 'running')
		  order by started_at nulls last, id`)
	if err != nil {
		return nil, fmt.Errorf("state: list job_task instances: %w", err)
	}
	defer rows.Close()
	var out []Instance
	for rows.Next() {
		var ins Instance
		var jobID *string
		if err := rows.Scan(&ins.ID, &ins.State, &ins.RAMMB, &jobID); err != nil {
			return nil, fmt.Errorf("state: scan job_task instance: %w", err)
		}
		if jobID != nil {
			ins.JobID = *jobID
			ins.Kind = "job_task"
		}
		out = append(out, ins)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("state: iterate job_task instances: %w", err)
	}
	return out, nil
}

func (s *PgStore) ListOrphanedJobInstances(ctx context.Context, limit int) ([]Instance, error) {
	if limit <= 0 {
		limit = 64
	}
	rows, err := s.pool.Query(ctx,
		`select i.id, i.state, i.ram_mb, coalesce(i.node_id::text, ''),
		        coalesce(i.job_id::text, ''), i.started_at
		   from instances i
		  where i.kind = 'job_task'
		    and i.state in ('waking', 'cold_booting', 'running')
		    and not exists (
		      select 1 from job_tasks t
		       where t.instance_id = i.id and t.status = 'claimed'
		    )
		  order by i.started_at nulls first, i.id
		  limit $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("state: list orphaned job instances: %w", err)
	}
	defer rows.Close()
	out := make([]Instance, 0)
	for rows.Next() {
		var ins Instance
		if err := rows.Scan(&ins.ID, &ins.State, &ins.RAMMB, &ins.NodeID, &ins.JobID, &ins.StartedAt); err != nil {
			return nil, fmt.Errorf("state: scan orphaned job instance: %w", err)
		}
		ins.Kind = "job_task"
		ins.Mode = string(InstanceModeJob)
		out = append(out, ins)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("state: iterate orphaned job instances: %w", err)
	}
	return out, nil
}

func (s *PgStore) CompleteJobTaskAttempt(ctx context.Context, p JobTaskCompletion) error {
	return s.jobTaskMarkTerminal(ctx, p.RunID, p.TaskIndex, p.InstanceID, p.LeaseToken, true,
		p.Status, p.ExitCode, p.ErrorClass, p.ErrorMessage, p.LogContent, p.LogTruncated,
		true, p.FinishedAt, p.OutputManifest, p)
}

// SettleRefusedJobTaskRetry implements JobTaskRetryRefusalStore.
func (s *PgStore) SettleRefusedJobTaskRetry(ctx context.Context, runID string, taskIndex, attempt int, decision workpolicy.Decision) (bool, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, fmt.Errorf("state: begin settle refused job task retry: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() //nolint:errcheck // no-op after commit
	encoded := policyJSON(&decision)
	tag, err := tx.Exec(ctx,
		`update job_tasks set work_decision = $4::jsonb
		 where run_id = $1::uuid and task_index = $2 and attempt = $3
		   and status in ('failed', 'timeout', 'oom')
		   and work_decision->>'action' = 'retry'`,
		runID, taskIndex, attempt, encoded)
	if err != nil {
		return false, fmt.Errorf("state: settle refused retry of task (%s, %d): %w", runID, taskIndex, err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if _, err := tx.Exec(ctx,
		`update job_task_attempts set work_decision = $4::jsonb
		 where run_id = $1::uuid and task_index = $2 and attempt = $3`,
		runID, taskIndex, attempt, encoded); err != nil {
		return false, fmt.Errorf("state: settle refused retry of task (%s, %d) attempt: %w", runID, taskIndex, err)
	}
	// Both counters move together (CHECK dead_letter_count <= tasks_failed),
	// as JobRunIncrementDeadLetter does; the recompute that follows recounts
	// tasks_failed from the task rows.
	if tag, err := tx.Exec(ctx,
		`update job_runs set dead_letter_count = dead_letter_count + 1, tasks_failed = tasks_failed + 1
		 where id = $1::uuid`, runID); err != nil {
		return false, fmt.Errorf("state: settle refused retry dead letter for run %s: %w", runID, err)
	} else if tag.RowsAffected() == 0 {
		return false, ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("state: commit settle refused job task retry: %w", err)
	}
	return true, nil
}
