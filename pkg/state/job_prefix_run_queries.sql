-- Jobs over a bucket prefix (ADR-20261211103408).

-- name: JobInputPrefixUpsert :exec
INSERT INTO job_input_prefixes (job_id, account_id, spec, incremental)
VALUES (sqlc.arg(job_id), sqlc.arg(account_id), sqlc.arg(spec), sqlc.arg(incremental))
ON CONFLICT (job_id) DO UPDATE
SET spec = EXCLUDED.spec, incremental = EXCLUDED.incremental, updated_at = now(),
    -- A new prefix starts from nothing: an older checkpoint is not its own.
    checkpoint_reset_at = CASE WHEN job_input_prefixes.spec = EXCLUDED.spec THEN job_input_prefixes.checkpoint_reset_at ELSE now() END
WHERE job_input_prefixes.account_id = EXCLUDED.account_id;

-- name: JobInputPrefixGet :one
SELECT job_id, account_id, spec, incremental, checkpoint_reset_at
FROM job_input_prefixes
WHERE job_id = sqlc.arg(job_id) AND account_id = sqlc.arg(account_id);

-- name: JobInputPrefixDelete :execrows
DELETE FROM job_input_prefixes WHERE job_id = sqlc.arg(job_id) AND account_id = sqlc.arg(account_id);

-- name: JobInputPrefixResetCheckpoint :execrows
UPDATE job_input_prefixes SET checkpoint_reset_at = now(), updated_at = now()
WHERE job_id = sqlc.arg(job_id) AND account_id = sqlc.arg(account_id);

-- name: JobPrefixCheckpoint :one
-- The checkpoint of an incremental job: the newest listing of its stored
-- prefix (the same spec) that ended with nothing to do, or whose run
-- succeeded, after the last reset. Runs over other prefixes do not count.
SELECT COALESCE(max(l.listed_at), 'epoch'::timestamptz)::timestamptz AS checkpoint
FROM job_input_prefixes p
JOIN job_prefix_listings l ON l.job_id = p.job_id AND l.spec = p.spec
LEFT JOIN job_runs r ON r.id = l.run_id
WHERE p.job_id = sqlc.arg(job_id)
  AND (l.status = 'empty' OR (l.status = 'listed' AND r.aggregate_status = 'succeeded'))
  AND l.listed_at > COALESCE(p.checkpoint_reset_at, 'epoch'::timestamptz);

-- name: JobPrefixListingInsert :exec
INSERT INTO job_prefix_listings (run_id, job_id, account_id, trigger_kind, spec, run_request, scheduled_for, schedule_revision)
VALUES (sqlc.arg(run_id), sqlc.arg(job_id), sqlc.arg(account_id), sqlc.arg(trigger_kind), sqlc.arg(spec), sqlc.arg(run_request),
        sqlc.narg(scheduled_for), sqlc.narg(schedule_revision));

-- name: JobPrefixListingClaim :one
-- Lease the oldest due listing. A lapsed lease is reclaimed.
UPDATE job_prefix_listings l
SET lease_token = sqlc.arg(lease_token), lease_expires_at = sqlc.arg(lease_expires_at),
    attempts = l.attempts + 1, listing_started_at = COALESCE(l.listing_started_at, now())
WHERE l.run_id = (
    SELECT d.run_id FROM job_prefix_listings d
    WHERE d.status = 'listing' AND d.next_attempt_at <= now()
      AND (d.lease_expires_at IS NULL OR d.lease_expires_at <= now())
    ORDER BY d.next_attempt_at
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
RETURNING l.run_id, l.job_id, l.account_id, l.trigger_kind, l.spec, l.run_request, l.attempts, l.created_at,
          l.scheduled_for, l.schedule_revision;

-- name: JobPrefixListingRecordResult :execrows
-- The listing's outcome, written before the run is created, so a crash
-- between the two resumes with the same objects and counts.
UPDATE job_prefix_listings
SET listed_count = sqlc.arg(listed_count), selected_count = sqlc.arg(selected_count),
    skipped_existing = sqlc.arg(skipped_existing), tasks = sqlc.arg(tasks),
    bucket_name = sqlc.arg(bucket_name), endpoint = sqlc.arg(endpoint), region = sqlc.arg(region),
    versioned = sqlc.arg(versioned), listed_at = sqlc.arg(listed_at)
WHERE run_id = sqlc.arg(run_id) AND status = 'listing' AND lease_token = sqlc.arg(lease_token);

-- name: JobPrefixListingFinish :execrows
UPDATE job_prefix_listings
SET status = sqlc.arg(status), finished_at = now(), lease_token = NULL, lease_expires_at = NULL
WHERE run_id = sqlc.arg(run_id) AND status = 'listing' AND lease_token = sqlc.arg(lease_token)
  AND sqlc.arg(status)::text IN ('listed', 'empty') AND listed_at IS NOT NULL;

-- name: JobPrefixListingFail :execrows
UPDATE job_prefix_listings
SET status = 'failed', finished_at = now(), lease_token = NULL, lease_expires_at = NULL,
    error_code = sqlc.arg(error_code), error_detail = sqlc.narg(error_detail)
WHERE run_id = sqlc.arg(run_id) AND status = 'listing' AND lease_token = sqlc.arg(lease_token);

-- name: JobPrefixListingRetry :execrows
UPDATE job_prefix_listings
SET lease_token = NULL, lease_expires_at = NULL, next_attempt_at = sqlc.arg(next_attempt_at),
    error_detail = sqlc.narg(error_detail)
WHERE run_id = sqlc.arg(run_id) AND status = 'listing' AND lease_token = sqlc.arg(lease_token);

-- name: JobPrefixListingCancel :execrows
UPDATE job_prefix_listings
SET status = 'cancelled', finished_at = now(), lease_token = NULL, lease_expires_at = NULL
WHERE run_id = sqlc.arg(run_id) AND account_id = sqlc.arg(account_id) AND status = 'listing';

-- name: JobPrefixListingRenew :one
-- Extends a held lease; no row when the lease moved on or the listing ended.
UPDATE job_prefix_listings SET lease_expires_at = sqlc.arg(lease_expires_at)
WHERE run_id = sqlc.arg(run_id) AND status = 'listing' AND lease_token = sqlc.arg(lease_token)
RETURNING true::boolean AS held;

-- name: JobPrefixListingGet :one
SELECT run_id, job_id, account_id, trigger_kind, spec, status, attempts, listed_count, selected_count,
       skipped_existing, tasks, listing_started_at, listed_at, bucket_name, endpoint, region, versioned,
       error_code, error_detail, created_at, finished_at, scheduled_for, schedule_revision
FROM job_prefix_listings
WHERE run_id = sqlc.arg(run_id) AND account_id = sqlc.arg(account_id);

-- name: JobPrefixListingsForJob :many
SELECT run_id, job_id, account_id, trigger_kind, spec, status, attempts, listed_count, selected_count,
       skipped_existing, tasks, listing_started_at, listed_at, bucket_name, endpoint, region, versioned,
       error_code, error_detail, created_at, finished_at, scheduled_for, schedule_revision
FROM job_prefix_listings
WHERE job_id = sqlc.arg(job_id) AND account_id = sqlc.arg(account_id)
ORDER BY created_at DESC
LIMIT sqlc.arg(row_limit);

-- name: JobPrefixListingForDispatch :one
-- What schedd adds to a prefix run's task environment, and whether the
-- listing finished: tasks of a run still listing wait.
SELECT l.status, l.spec, l.bucket_name, l.endpoint, l.region, l.versioned
FROM job_prefix_listings l
WHERE l.run_id = sqlc.arg(run_id);

-- name: JobRunObjectsDelete :one
-- Clears a listing's objects while lease holds it; held is false (and
-- nothing is deleted) once the lease moved on. The row lock keeps a claim
-- from taking the listing mid-statement.
WITH held AS (
    SELECT h.run_id FROM job_prefix_listings h
    WHERE h.run_id = sqlc.arg(run_id) AND h.status = 'listing' AND h.lease_token = sqlc.arg(lease_token)
    FOR UPDATE
), gone AS (
    DELETE FROM job_run_objects o USING held WHERE o.run_id = held.run_id
    RETURNING 1
)
SELECT EXISTS (SELECT 1 FROM held)::boolean AS held;

-- name: JobRunObjectsInsertBatch :one
-- One page of a run's selection as a JSON array, written only while lease
-- holds the listing; the lister writes at most 1,000 per call.
WITH held AS (
    SELECT h.run_id FROM job_prefix_listings h
    WHERE h.run_id = sqlc.arg(run_id) AND h.status = 'listing' AND h.lease_token = sqlc.arg(lease_token)
    FOR UPDATE
), added AS (
    INSERT INTO job_run_objects (run_id, ordinal, task_index, key, version_id, size, etag, last_modified)
    SELECT held.run_id, o.ordinal, o.task_index, o.key, NULLIF(o.version_id, ''), o.size, NULLIF(o.etag, ''), o.last_modified
    FROM held, jsonb_to_recordset(sqlc.arg(objects)::jsonb)
         AS o(ordinal int, task_index int, key text, version_id text, size bigint, etag text, last_modified timestamptz)
    RETURNING 1
)
SELECT EXISTS (SELECT 1 FROM held)::boolean AS held;

-- name: JobRunObjectsForTask :many
SELECT ordinal, key, version_id, size, etag, last_modified
FROM job_run_objects
WHERE run_id = sqlc.arg(run_id) AND task_index = sqlc.arg(task_index)
ORDER BY ordinal;

-- name: JobTaskRuntimeAuthority :one
-- The live attempt a runtime call presents a capability for.
SELECT t.status, t.attempt, COALESCE(t.instance_id::text, '')::text AS instance_id, COALESCE(t.lease_token::text, '')::text AS lease_token,
       t.lease_expires_at, r.account_id, r.job_id, r.aggregate_status
FROM job_tasks t
JOIN job_runs r ON r.id = t.run_id
WHERE t.run_id = sqlc.arg(run_id) AND t.task_index = sqlc.arg(task_index);

-- name: ObjectWorkloadJobCredentialInsert :exec
INSERT INTO object_storage_workload_credentials
    (id, account_id, bucket_id, caller_app_id, instance_id, access_key_id, secret_sealed, kid, permission, key_prefix,
     created_at, expires_at, job_run_id, task_index, write_key_prefix)
VALUES (sqlc.arg(id), sqlc.arg(account_id), sqlc.arg(bucket_id), NULL, sqlc.arg(instance_id), sqlc.arg(access_key_id),
        sqlc.arg(secret_sealed), sqlc.arg(kid), sqlc.arg(permission), sqlc.narg(key_prefix),
        sqlc.arg(created_at), sqlc.arg(expires_at), sqlc.arg(job_run_id), sqlc.arg(task_index), sqlc.narg(write_key_prefix));

-- name: EnvironmentJobPrefixBucket :one
-- The live bucket a GitOps schedule's input_prefix names
-- (ADR-20261211103408 amendment 1).
SELECT id, account_id, state
FROM object_buckets
WHERE app_id = sqlc.arg(app_id) AND scope = sqlc.arg(scope) AND name = sqlc.arg(name) AND state <> 'deleted';

-- name: JobPrefixOccurrenceRecord :exec
-- A scheduled listing's occurrence (ADR-20261211103408 amendment 1), linked
-- to its run when there is one; the job_runs trigger then moves it with the
-- run. A linked occurrence starts at the run's current status, because a run
-- cancelled before the link never changes status again. A retried listing
-- finds the occurrence already recorded.
WITH linked_run AS (
    SELECT r.id, r.aggregate_status, r.finished_at,
        (SELECT min(t.started_at) FROM job_tasks t WHERE t.run_id = r.id) AS first_started
    FROM job_runs r
    WHERE r.id = sqlc.narg(job_run_id)::uuid
), recorded AS (
    INSERT INTO schedule_occurrences (account_id, job_id, schedule_revision, scheduled_for, start_deadline_at,
        schedule_policy, status, reason, job_run_id, started_at, finished_at)
    SELECT sqlc.arg(account_id)::uuid, sqlc.arg(job_id)::uuid, sqlc.arg(schedule_revision)::bigint,
        sqlc.arg(scheduled_for)::timestamptz, sqlc.narg(start_deadline_at)::timestamptz, sqlc.arg(schedule_policy)::jsonb,
        CASE
            WHEN lr.id IS NULL THEN sqlc.arg(status)::text
            WHEN lr.aggregate_status IN ('queued', 'running', 'succeeded', 'cancelled') THEN lr.aggregate_status
            ELSE 'failed' END,
        sqlc.arg(reason)::text, lr.id,
        CASE WHEN lr.id IS NULL THEN sqlc.narg(finished_at)::timestamptz ELSE lr.first_started END,
        CASE
            WHEN lr.id IS NULL THEN sqlc.narg(finished_at)::timestamptz
            WHEN lr.aggregate_status IN ('succeeded', 'failed', 'cancelled', 'dead_letter')
                THEN COALESCE(lr.finished_at, clock_timestamp())
            ELSE NULL END
    FROM (SELECT 1) AS one
    LEFT JOIN linked_run lr ON true
    ON CONFLICT (job_id, schedule_revision, scheduled_for) WHERE job_id IS NOT NULL DO NOTHING
    RETURNING id, job_run_id
)
UPDATE job_runs r SET occurrence_id = recorded.id
FROM recorded
WHERE r.id = recorded.job_run_id AND r.occurrence_id IS NULL;

-- name: EnvironmentJobPrefixStored :one
-- A managed Job's stored prefix and the bucket it names, for the GitOps
-- readiness check (ADR-20261211103408 amendment 1).
SELECT p.spec, p.incremental, b.app_id AS bucket_app_id, b.scope AS bucket_scope, b.name AS bucket_name
FROM job_input_prefixes p
LEFT JOIN object_buckets b ON b.id::text = p.spec->>'bucket_id'
WHERE p.job_id = sqlc.arg(job_id);

-- name: JobPrefixListingStatusForReplay :one
-- A replayed run's listing, held while its replay copies it
-- (ADR-20261211103408 amendment 2).
SELECT status FROM job_prefix_listings WHERE run_id = sqlc.arg(run_id) FOR SHARE;

-- name: JobPrefixListingReplayCopy :execrows
-- A replay's listing (ADR-20261211103408 amendment 2): the source's spec,
-- bucket and listing time, finished as listed. Keeping the source's
-- listed_at makes the checkpoint a succeeded replay sets the one the
-- source would have set.
INSERT INTO job_prefix_listings (run_id, job_id, account_id, trigger_kind, spec, run_request, status,
    listed_count, selected_count, skipped_existing, tasks, listing_started_at, listed_at,
    bucket_name, endpoint, region, versioned, finished_at)
SELECT sqlc.arg(run_id)::uuid, s.job_id, s.account_id, 'manual', s.spec, s.run_request, 'listed',
    s.listed_count,
    (SELECT count(*) FROM job_run_objects o
     WHERE o.run_id = s.run_id AND o.task_index = ANY(sqlc.arg(source_task_indexes)::int[]))::int,
    0, sqlc.arg(tasks)::int, s.listing_started_at, s.listed_at, s.bucket_name, s.endpoint, s.region, s.versioned, now()
FROM job_prefix_listings s
WHERE s.run_id = sqlc.arg(source_run_id)::uuid AND s.status = 'listed';

-- name: JobRunObjectsReplayCopy :execrows
-- A replay's objects: those of the source's replayed tasks, the task at
-- source_task_indexes[i] (1-based) becoming the replay's task i-1.
INSERT INTO job_run_objects (run_id, ordinal, task_index, key, version_id, size, etag, last_modified)
SELECT sqlc.arg(run_id)::uuid, o.ordinal,
    array_position(sqlc.arg(source_task_indexes)::int[], o.task_index) - 1,
    o.key, o.version_id, o.size, o.etag, o.last_modified
FROM job_run_objects o
WHERE o.run_id = sqlc.arg(source_run_id)::uuid AND o.task_index = ANY(sqlc.arg(source_task_indexes)::int[]);
