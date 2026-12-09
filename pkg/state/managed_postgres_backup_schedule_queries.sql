-- name: GetNativePostgresBackupSchedule :one
SELECT * FROM native_postgres_backup_schedules
WHERE database_id = @database_id AND owner_id = @owner_id AND org_id = @org_id;

-- name: SaveNativePostgresBackupSchedule :one
INSERT INTO native_postgres_backup_schedules AS s
(database_id, owner_id, org_id, bucket_account_id, bucket_app_id, bucket_id, utc_minute, next_run_at, retry_at)
VALUES (@database_id, @owner_id, @org_id, @bucket_account_id, @bucket_app_id, @bucket_id, @utc_minute, @next_run_at, @next_run_at)
ON CONFLICT (database_id) DO UPDATE SET
    bucket_account_id = EXCLUDED.bucket_account_id,
    bucket_app_id = EXCLUDED.bucket_app_id,
    bucket_id = EXCLUDED.bucket_id,
    utc_minute = EXCLUDED.utc_minute,
    configuration_id = gen_random_uuid(),
    next_run_at = EXCLUDED.next_run_at,
    retry_at = EXCLUDED.retry_at,
    run_id = NULL, run_deadline = NULL, export_queued = false, lease_token = NULL, lease_until = NULL,
    last_success_at = CASE WHEN (s.bucket_id, s.bucket_account_id, s.bucket_app_id) = (EXCLUDED.bucket_id, EXCLUDED.bucket_account_id, EXCLUDED.bucket_app_id) THEN s.last_success_at END,
    last_archive_key = CASE WHEN (s.bucket_id, s.bucket_account_id, s.bucket_app_id) = (EXCLUDED.bucket_id, EXCLUDED.bucket_account_id, EXCLUDED.bucket_app_id) THEN s.last_archive_key END,
    last_manifest_archive_key = CASE WHEN (s.bucket_id, s.bucket_account_id, s.bucket_app_id) = (EXCLUDED.bucket_id, EXCLUDED.bucket_account_id, EXCLUDED.bucket_app_id) THEN s.last_manifest_archive_key END,
    last_manifest_sha256 = CASE WHEN (s.bucket_id, s.bucket_account_id, s.bucket_app_id) = (EXCLUDED.bucket_id, EXCLUDED.bucket_account_id, EXCLUDED.bucket_app_id) THEN s.last_manifest_sha256 END,
    verification_pending = s.verification_pending AND
        (s.bucket_id, s.bucket_account_id, s.bucket_app_id) = (EXCLUDED.bucket_id, EXCLUDED.bucket_account_id, EXCLUDED.bucket_app_id),
    last_error_code = NULL
WHERE s.owner_id = EXCLUDED.owner_id
  AND s.org_id = EXCLUDED.org_id AND NOT s.refresh_run
  AND (s.lease_until IS NULL OR s.lease_until <= clock_timestamp())
  AND (s.bucket_id, s.bucket_account_id, s.bucket_app_id, s.utc_minute)
      IS DISTINCT FROM (EXCLUDED.bucket_id, EXCLUDED.bucket_account_id, EXCLUDED.bucket_app_id, EXCLUDED.utc_minute)
RETURNING *;

-- name: SetNativePostgresBackupVerificationPolicy :one
UPDATE native_postgres_backup_schedules SET
    verification_policy_subject = @policy_subject,
    configuration_id = CASE WHEN verification_policy_subject <> @policy_subject THEN gen_random_uuid() ELSE configuration_id END,
    verification_pending = verification_pending AND @policy_subject::text <> ''
WHERE database_id = @database_id AND owner_id = @owner_id AND org_id = @org_id
  AND (NOT refresh_run OR verification_policy_subject = @policy_subject)
RETURNING *;

-- name: DeleteNativePostgresBackupSchedule :execrows
DELETE FROM native_postgres_backup_schedules
WHERE database_id = @database_id AND owner_id = @owner_id AND org_id = @org_id
  AND NOT refresh_run AND (lease_until IS NULL OR lease_until <= clock_timestamp());

-- name: ClaimNativePostgresBackupSchedule :one
UPDATE native_postgres_backup_schedules SET
    lease_token = @lease_token,
    lease_until = clock_timestamp() + make_interval(secs => @lease_seconds::double precision),
    run_id = COALESCE(run_id, @run_id),
    run_deadline = COALESCE(run_deadline, clock_timestamp() + interval '3 hours')
WHERE database_id = (
    SELECT s.database_id FROM native_postgres_backup_schedules s
    JOIN managed_postgres_databases d ON d.id = s.database_id
    WHERE d.state = 'ready' AND d.account_id::text = s.owner_id AND coalesce(d.org_id::text, '') = s.org_id
      AND (s.next_run_at <= clock_timestamp() OR s.refresh_run) AND s.retry_at <= clock_timestamp()
      AND (s.lease_until IS NULL OR s.lease_until <= clock_timestamp())
    ORDER BY s.retry_at, s.database_id LIMIT 1 FOR UPDATE OF s SKIP LOCKED
)
RETURNING *;

-- name: RenewNativePostgresBackupScheduleLease :execrows
UPDATE native_postgres_backup_schedules
SET lease_until = clock_timestamp() + make_interval(secs => @lease_seconds::double precision)
WHERE database_id = @database_id AND lease_token = @lease_token AND lease_until > clock_timestamp();

-- name: RetryNativePostgresBackupSchedule :execrows
UPDATE native_postgres_backup_schedules SET
    lease_token = NULL, lease_until = NULL,
    retry_at = clock_timestamp() + make_interval(secs => @retry_seconds::double precision),
    export_queued = @export_queued,
    last_manifest_archive_key = COALESCE(sqlc.narg(archive_key), last_manifest_archive_key),
    last_manifest_sha256 = COALESCE(sqlc.narg(manifest_sha256), last_manifest_sha256),
    last_error_code = NULLIF(@error_code::text, '')
WHERE database_id = @database_id AND lease_token = @lease_token AND lease_until > clock_timestamp();

-- name: FinishNativePostgresBackupSchedule :execrows
UPDATE native_postgres_backup_schedules SET
    lease_token = NULL, lease_until = NULL, run_id = NULL, run_deadline = NULL, export_queued = false,
    refresh_run = false,
    next_run_at = CASE WHEN refresh_run THEN next_run_at ELSE @next_run_at END,
    retry_at = CASE WHEN refresh_run THEN next_run_at ELSE @next_run_at END,
    last_success_at = COALESCE(sqlc.narg(success_at), last_success_at),
    last_archive_key = COALESCE(sqlc.narg(archive_key), last_archive_key),
    last_manifest_archive_key = COALESCE(sqlc.narg(archive_key), last_manifest_archive_key),
    last_manifest_sha256 = COALESCE(sqlc.narg(manifest_sha256), last_manifest_sha256),
    last_scheduled_archive_key = CASE
        WHEN sqlc.narg(success_at)::timestamptz IS NULL THEN last_scheduled_archive_key
        WHEN NOT refresh_run AND verification_policy_subject <> '' THEN sqlc.narg(archive_key)::text END,
    last_scheduled_at = CASE
        WHEN sqlc.narg(success_at)::timestamptz IS NULL THEN last_scheduled_at
        WHEN NOT refresh_run AND verification_policy_subject <> '' THEN next_run_at END,
    last_scheduled_configuration_id = CASE
        WHEN sqlc.narg(success_at)::timestamptz IS NULL THEN last_scheduled_configuration_id
        WHEN NOT refresh_run AND verification_policy_subject <> '' THEN configuration_id END,
    verification_pending = CASE WHEN sqlc.narg(success_at)::timestamptz IS NULL THEN verification_pending
        ELSE NOT refresh_run AND verification_policy_subject <> '' AND sqlc.narg(archive_key)::text IS NOT NULL AND sqlc.narg(manifest_sha256)::text IS NOT NULL END,
    last_error_code = NULLIF(@error_code::text, '')
WHERE database_id = @database_id AND lease_token = @lease_token AND lease_until > clock_timestamp();

-- name: GetNativePostgresBackupVerification :one
SELECT * FROM native_postgres_backup_verifications
WHERE database_id = @database_id AND owner_id = @owner_id AND org_id = @org_id AND id = @id;

-- name: LatestNativePostgresBackupVerification :one
SELECT v.* FROM native_postgres_backup_verifications v
WHERE v.database_id = @database_id AND v.owner_id = @owner_id AND v.org_id = @org_id
  AND (NOT @passed_only::boolean OR v.state = 'passed')
  AND (NOT @delivery_verdict::boolean OR (
      v.state IN ('passed', 'failed') AND EXISTS (
          SELECT 1 FROM native_postgres_backup_schedules s
          WHERE s.database_id = v.database_id AND s.owner_id = v.owner_id AND s.org_id = v.org_id
            AND (v.archive_key, v.delivered_at, v.bucket_account_id, v.bucket_app_id, v.bucket_id)
                = (s.last_archive_key, s.last_success_at, s.bucket_account_id, s.bucket_app_id, s.bucket_id)
      )
  ))
ORDER BY v.created_at DESC, v.id DESC LIMIT 1;

-- name: StartNativePostgresBackupVerification :one
WITH admitted AS (
    INSERT INTO native_postgres_backup_verifications
    (database_id, id, owner_id, org_id, policy_subject, bucket_account_id, bucket_app_id, bucket_id, archive_key, manifest_sha256, delivered_at)
    SELECT s.database_id, @id, s.owner_id, s.org_id, @policy_subject, s.bucket_account_id, s.bucket_app_id, s.bucket_id,
           s.last_archive_key, COALESCE(CASE WHEN s.last_manifest_archive_key = s.last_archive_key THEN s.last_manifest_sha256 END, @legacy_manifest_sha256::text), s.last_success_at
    FROM native_postgres_backup_schedules s
    JOIN managed_postgres_databases d ON d.id = s.database_id
    WHERE s.database_id = @database_id AND s.owner_id = @owner_id AND s.org_id = @org_id
      AND s.last_archive_key = @archive_key AND s.last_success_at = @delivered_at AND s.bucket_id = @bucket_id
      AND NOT s.verification_pending
      AND NOT EXISTS (
          SELECT 1 FROM native_postgres_backup_refreshes r
          WHERE r.database_id = s.database_id AND r.finished_at IS NULL
            AND (r.verification_id = @id OR r.archive_key = s.last_archive_key)
      )
      AND d.state = 'ready' AND d.account_id::text = s.owner_id AND COALESCE(d.org_id::text, '') = s.org_id
      AND NOT EXISTS (
          SELECT 1 FROM native_postgres_backup_verifications v
          WHERE v.database_id = s.database_id AND v.created_at > clock_timestamp() - interval '1 minute'
      )
    FOR UPDATE OF s
    ON CONFLICT DO NOTHING
    RETURNING *
), pinned AS (
    -- Keep legacy verification usable after the authenticated export expires.
    UPDATE native_postgres_backup_schedules s
    SET last_manifest_archive_key = a.archive_key, last_manifest_sha256 = a.manifest_sha256
    FROM admitted a
    WHERE s.database_id = a.database_id
      AND (s.last_manifest_archive_key, s.last_manifest_sha256)
          IS DISTINCT FROM (a.archive_key, a.manifest_sha256)
)
SELECT * FROM admitted;

-- name: AdmitNativePostgresScheduledBackupVerification :execrows
WITH candidate AS (
    SELECT s.* FROM native_postgres_backup_schedules s
    JOIN managed_postgres_databases d ON d.id = s.database_id
    WHERE s.verification_pending AND s.verification_policy_subject <> ''
      AND s.last_success_at IS NOT NULL AND s.last_archive_key = s.last_manifest_archive_key
      AND s.last_manifest_sha256 IS NOT NULL
      AND d.state = 'ready' AND d.account_id::text = s.owner_id AND COALESCE(d.org_id::text, '') = s.org_id
      AND NOT EXISTS (
          SELECT 1 FROM native_postgres_backup_verifications v
          WHERE v.database_id = s.database_id AND v.finished_at IS NULL
      )
      AND NOT EXISTS (
          SELECT 1 FROM native_postgres_reviewed_backup_first_runs r
          WHERE (r.database_id, r.configuration_id, r.scheduled_at, r.archive_key) =
                (s.database_id, s.last_scheduled_configuration_id, s.last_scheduled_at, s.last_archive_key)
            AND s.last_scheduled_archive_key = s.last_archive_key
            AND r.state = 'awaiting_verification'
            AND r.delivered_at <= statement_timestamp() - interval '3 hours'
      )
    ORDER BY s.last_success_at, s.database_id
    LIMIT 1 FOR UPDATE OF s SKIP LOCKED
), admitted AS (
    INSERT INTO native_postgres_backup_verifications
    (database_id, id, owner_id, org_id, policy_subject, bucket_account_id, bucket_app_id, bucket_id, archive_key, manifest_sha256, delivered_at,
     scheduled_at, schedule_configuration_id)
    SELECT database_id, @id, owner_id, org_id, verification_policy_subject, bucket_account_id, bucket_app_id,
           bucket_id, last_archive_key, last_manifest_sha256, last_success_at,
           CASE WHEN last_scheduled_archive_key = last_archive_key THEN last_scheduled_at END,
           CASE WHEN last_scheduled_archive_key = last_archive_key THEN last_scheduled_configuration_id END
    FROM candidate
    ON CONFLICT DO NOTHING
    RETURNING database_id
)
UPDATE native_postgres_backup_schedules s SET verification_pending = false
FROM admitted WHERE s.database_id = admitted.database_id;

-- name: ClaimNativePostgresBackupVerification :one
UPDATE native_postgres_backup_verifications v SET
    lease_token = @lease_token,
    lease_until = clock_timestamp() + make_interval(secs => @lease_seconds::double precision),
    started_at = COALESCE(v.started_at, CASE
        WHEN v.state <> 'queued' OR v.lease_token IS NOT NULL THEN v.created_at
        ELSE clock_timestamp()
    END)
WHERE (v.database_id, v.id) = (
    SELECT pending.database_id, pending.id FROM native_postgres_backup_verifications pending
    WHERE pending.finished_at IS NULL AND pending.retry_at <= clock_timestamp()
      AND (pending.lease_until IS NULL OR pending.lease_until <= clock_timestamp())
    ORDER BY pending.retry_at, pending.database_id LIMIT 1 FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: RenewNativePostgresBackupVerificationLease :execrows
UPDATE native_postgres_backup_verifications
SET lease_until = clock_timestamp() + make_interval(secs => @lease_seconds::double precision)
WHERE database_id = @database_id AND id = @id AND lease_token = @lease_token
  AND finished_at IS NULL AND lease_until > clock_timestamp();

-- name: AdvanceNativePostgresBackupVerification :execrows
UPDATE native_postgres_backup_verifications SET
    state = @state, error_code = @error_code, cleanup_code = @cleanup_code,
    captured_at = COALESCE(sqlc.narg(captured_at), captured_at),
    checked_at = COALESCE(sqlc.narg(checked_at), checked_at),
    cleanup_started_at = CASE WHEN @state = 'cleaning_up' THEN COALESCE(cleanup_started_at, clock_timestamp())
        ELSE cleanup_started_at END,
    finished_at = CASE WHEN @state IN ('passed', 'failed') THEN clock_timestamp() END,
    retry_at = clock_timestamp() + make_interval(secs => @retry_seconds::double precision),
    lease_token = NULL, lease_until = NULL
WHERE database_id = @database_id AND id = @id AND lease_token = @lease_token AND lease_until > clock_timestamp();

-- name: PruneNativePostgresBackupVerifications :exec
DELETE FROM native_postgres_backup_verifications
WHERE (database_id, id) IN (
    SELECT database_id, id FROM native_postgres_backup_verifications
    WHERE finished_at < clock_timestamp() - interval '30 days'
    ORDER BY finished_at LIMIT 100
);

-- name: ReadNativePostgresRecoveryBackupDeliveries :many
SELECT sqlc.embed(s), COALESCE(e.manifest, 'null'::jsonb) AS legacy_manifest
FROM native_postgres_backup_schedules s
JOIN managed_postgres_databases d ON d.id = s.database_id
 AND d.account_id::text = s.owner_id AND COALESCE(d.org_id::text, '') = s.org_id
LEFT JOIN native_postgres_exports e ON e.database_id = s.database_id
 AND e.owner_id = s.owner_id AND e.org_id = s.org_id
 AND e.id = substring(s.last_archive_key from '/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})[.]dump$')::uuid
 AND e.state = 'ready' AND e.expires_at > clock_timestamp()
 AND (s.last_manifest_sha256 IS NULL OR s.last_manifest_archive_key IS DISTINCT FROM s.last_archive_key)
WHERE d.id = ANY(@database_ids::uuid[]);

-- name: ReadNativePostgresRecoveryBackupRuns :many
WITH requested AS (
    SELECT false AS passed_only, false AS delivery_verdict
    UNION ALL SELECT true, false
    UNION ALL SELECT false, true
)
SELECT sqlc.embed(v), requested.passed_only, requested.delivery_verdict
FROM managed_postgres_databases d
LEFT JOIN native_postgres_backup_schedules s ON s.database_id = d.id
    AND s.owner_id = d.account_id::text AND s.org_id = COALESCE(d.org_id::text, '')
CROSS JOIN requested
CROSS JOIN LATERAL (
    SELECT candidate.id
    FROM native_postgres_backup_verifications candidate
    WHERE candidate.database_id = d.id AND candidate.owner_id = d.account_id::text
      AND candidate.org_id = COALESCE(d.org_id::text, '')
      AND (NOT requested.passed_only OR candidate.state = 'passed')
      AND (NOT requested.delivery_verdict OR (
          candidate.state IN ('passed', 'failed')
          AND (candidate.archive_key, candidate.delivered_at, candidate.bucket_account_id, candidate.bucket_app_id, candidate.bucket_id)
              = (s.last_archive_key, s.last_success_at, s.bucket_account_id, s.bucket_app_id, s.bucket_id)
      ))
    ORDER BY candidate.created_at DESC, candidate.id DESC LIMIT 1
) picked
JOIN native_postgres_backup_verifications v ON v.database_id = d.id AND v.id = picked.id
WHERE d.id = ANY(@database_ids::uuid[]);

-- name: ReadNativePostgresReviewedBackupRefresh :one
SELECT sqlc.embed(s), d.state AS database_state, EXISTS (
    SELECT 1 FROM native_postgres_backup_refreshes active
    WHERE active.database_id = s.database_id AND active.finished_at IS NULL
)::boolean AS refresh_active
FROM native_postgres_backup_schedules s
JOIN managed_postgres_databases d ON d.id = s.database_id
  AND d.account_id::text = s.owner_id AND COALESCE(d.org_id::text, '') = s.org_id
WHERE s.database_id = @database_id AND s.owner_id = @owner_id AND s.org_id = @org_id;

-- name: LockNativePostgresBackupRefreshSchedule :one
SELECT s.* FROM native_postgres_backup_schedules s
JOIN managed_postgres_databases d ON d.id = s.database_id
WHERE s.database_id = @database_id AND s.owner_id = @owner_id AND s.org_id = @org_id
  AND d.state = 'ready' AND d.account_id::text = s.owner_id AND COALESCE(d.org_id::text, '') = s.org_id
FOR UPDATE OF s;

-- name: GetNativePostgresBackupRefresh :one
SELECT * FROM native_postgres_backup_refreshes
WHERE database_id = @database_id AND owner_id = @owner_id AND org_id = @org_id AND id = @id;

-- name: InsertNativePostgresBackupRefresh :one
INSERT INTO native_postgres_backup_refreshes
(database_id, id, owner_id, org_id, policy_subject, configuration_id, plan_digest, bucket_account_id, bucket_app_id, bucket_id, batch_id)
VALUES (@database_id, @id, @owner_id, @org_id, @policy_subject, @configuration_id, @plan_digest, @bucket_account_id, @bucket_app_id, @bucket_id, sqlc.narg(batch_id))
ON CONFLICT DO NOTHING RETURNING *;

-- name: ReserveNativePostgresBackupRefreshSchedule :execrows
UPDATE native_postgres_backup_schedules SET
    refresh_run = true, run_id = @archive_id, run_deadline = clock_timestamp() + interval '3 hours', retry_at = clock_timestamp()
WHERE database_id = @database_id AND run_id IS NULL AND configuration_id = @configuration_id;

-- name: FinishNativePostgresBackupRefreshDelivery :execrows
UPDATE native_postgres_backup_refreshes SET
    state = CASE WHEN @error_code::text = '' THEN 'awaiting_verification' ELSE 'failed' END,
    delivered_at = sqlc.narg(delivered_at), archive_key = sqlc.narg(archive_key),
    manifest_sha256 = sqlc.narg(manifest_sha256), error_code = @error_code,
    finished_at = CASE WHEN @error_code <> '' THEN clock_timestamp() END
WHERE database_id = @database_id AND archive_id = @archive_id AND state = 'delivering';

-- name: AdmitNativePostgresRefreshVerification :execrows
WITH candidate AS (
    SELECT r.* FROM native_postgres_backup_refreshes r
    JOIN managed_postgres_databases d ON d.id = r.database_id
    WHERE r.state = 'awaiting_verification' AND d.state = 'ready'
      AND r.delivered_at > statement_timestamp() - interval '3 hours'
      AND d.account_id::text = r.owner_id AND COALESCE(d.org_id::text, '') = r.org_id
      AND NOT EXISTS (
          SELECT 1 FROM native_postgres_backup_verifications v
          WHERE v.database_id = r.database_id AND v.finished_at IS NULL
      )
    ORDER BY r.delivered_at, r.database_id LIMIT 1 FOR UPDATE OF r SKIP LOCKED
), admitted AS (
    INSERT INTO native_postgres_backup_verifications
    (database_id, id, owner_id, org_id, policy_subject, bucket_account_id, bucket_app_id, bucket_id, archive_key, manifest_sha256, delivered_at)
    SELECT database_id, verification_id, owner_id, org_id, policy_subject, bucket_account_id, bucket_app_id,
           bucket_id, archive_key, manifest_sha256, delivered_at
    FROM candidate ON CONFLICT DO NOTHING RETURNING database_id, id
)
UPDATE native_postgres_backup_refreshes r SET state = 'verifying'
FROM admitted WHERE (r.database_id, r.verification_id) = (admitted.database_id, admitted.id);

-- name: FinishNativePostgresBackupRefreshVerification :exec
UPDATE native_postgres_backup_refreshes SET
    state = @state, finished_at = clock_timestamp(), error_code = @error_code
WHERE database_id = @database_id AND verification_id = @verification_id AND state = 'verifying';

-- name: PruneNativePostgresBackupRefreshes :exec
DELETE FROM native_postgres_backup_refreshes
WHERE (database_id, id) IN (
    SELECT f.database_id, f.id FROM native_postgres_backup_refreshes f
    WHERE f.finished_at < clock_timestamp() - interval '30 days' AND f.batch_id IS NULL
      AND NOT EXISTS (SELECT 1 FROM native_postgres_reviewed_backup_recoveries l
                      WHERE (l.database_id, l.operation_id) = (f.database_id, f.id))
    ORDER BY f.finished_at LIMIT 100
);

-- name: ReconcileNativePostgresBackupRefreshes :exec
-- Take the schedule lock before the refresh, as the delivery worker does.
WITH unavailable AS (
    SELECT s.database_id, r.id
    FROM native_postgres_backup_schedules s
    JOIN managed_postgres_databases d ON d.id = s.database_id
    JOIN native_postgres_backup_refreshes r ON r.database_id = s.database_id AND r.archive_id = s.run_id
        AND r.owner_id = s.owner_id AND r.org_id = s.org_id
    WHERE s.refresh_run AND r.state = 'delivering'
      AND (s.lease_until IS NULL OR s.lease_until <= clock_timestamp())
      AND (d.state = 'deleted' OR d.account_id::text <> s.owner_id OR COALESCE(d.org_id::text, '') <> s.org_id
           OR (d.state <> 'ready' AND s.run_deadline <= clock_timestamp()))
    ORDER BY r.created_at LIMIT 100 FOR UPDATE OF s SKIP LOCKED
), released AS (
    UPDATE native_postgres_backup_schedules s SET
        run_id = NULL, run_deadline = NULL, refresh_run = false, export_queued = false,
        lease_token = NULL, lease_until = NULL, retry_at = s.next_run_at, last_error_code = 'source_unavailable'
    FROM unavailable u WHERE s.database_id = u.database_id
    RETURNING u.database_id, u.id
), stalled AS (
    SELECT pending.database_id, pending.id,
        CASE WHEN pending.state = 'awaiting_verification' AND d.state = 'ready'
                  AND d.account_id::text = pending.owner_id AND COALESCE(d.org_id::text, '') = pending.org_id
             THEN 'verification_admission_timeout' ELSE 'source_unavailable' END AS error_code
    FROM native_postgres_backup_refreshes pending
    JOIN managed_postgres_databases d ON d.id = pending.database_id
    LEFT JOIN native_postgres_backup_schedules s ON s.database_id = pending.database_id
    WHERE (pending.state = 'delivering' AND
           (s.run_id IS DISTINCT FROM pending.archive_id OR NOT s.refresh_run
            OR (s.owner_id, s.org_id) IS DISTINCT FROM (pending.owner_id, pending.org_id)))
       OR (pending.state = 'awaiting_verification' AND
           (d.state = 'deleted' OR pending.delivered_at <= statement_timestamp() - interval '3 hours'))
    ORDER BY pending.created_at LIMIT 100 FOR UPDATE OF pending SKIP LOCKED
), failed AS (
    SELECT database_id, id, 'source_unavailable' AS error_code FROM released
    UNION ALL
    SELECT database_id, id, error_code FROM stalled
)
UPDATE native_postgres_backup_refreshes r SET
    state = 'failed', finished_at = clock_timestamp(), error_code = failed.error_code
FROM failed WHERE (r.database_id, r.id) = (failed.database_id, failed.id);

-- name: ExpireUnavailableReviewedBackupFirstRunDeliveries :exec
-- Lock the schedule first so the normal completion trigger settles its matching receipt.
WITH expired AS (
    SELECT s.database_id, date_trunc('day', statement_timestamp(), 'UTC') + make_interval(mins => s.utc_minute) AS utc_slot
    FROM native_postgres_backup_schedules s
    JOIN managed_postgres_databases d ON d.id = s.database_id
    JOIN native_postgres_reviewed_backup_first_runs r
      ON (r.database_id, r.configuration_id, r.scheduled_at, r.run_id) =
         (s.database_id, s.configuration_id, s.next_run_at, s.run_id)
    WHERE r.state = 'delivering' AND NOT s.refresh_run AND d.state NOT IN ('ready', 'deleted')
      AND s.run_deadline <= statement_timestamp()
      AND (s.lease_until IS NULL OR s.lease_until <= statement_timestamp())
    ORDER BY s.run_deadline, s.database_id LIMIT 100 FOR UPDATE OF s SKIP LOCKED
), next_slots AS (
    SELECT database_id,
        CASE WHEN utc_slot > statement_timestamp() THEN utc_slot ELSE utc_slot + interval '24 hours' END AS next_run_at
    FROM expired
)
UPDATE native_postgres_backup_schedules s SET
    run_id = NULL, run_deadline = NULL, export_queued = false, lease_token = NULL, lease_until = NULL,
    next_run_at = n.next_run_at, retry_at = n.next_run_at, last_error_code = 'run_deadline_exceeded'
FROM next_slots n WHERE s.database_id = n.database_id;

-- name: ExpireReviewedBackupFirstRunVerificationWaits :exec
-- Serialize with scheduled verification admission on the schedule row.
WITH expired AS (
    SELECT s.database_id, r.plan_id,
           CASE WHEN d.state = 'ready' AND d.account_id::text = s.owner_id AND COALESCE(d.org_id::text, '') = s.org_id
                THEN 'verification_admission_timeout' ELSE 'source_unavailable' END AS error_code
    FROM native_postgres_backup_schedules s
    JOIN managed_postgres_databases d ON d.id = s.database_id
    JOIN native_postgres_reviewed_backup_first_runs r
      ON (r.database_id, r.configuration_id, r.scheduled_at, r.archive_key) =
         (s.database_id, s.last_scheduled_configuration_id, s.last_scheduled_at, s.last_archive_key)
    WHERE r.state = 'awaiting_verification' AND s.verification_pending
      AND s.last_scheduled_archive_key = s.last_archive_key
      AND r.delivered_at <= statement_timestamp() - interval '3 hours'
      AND d.state <> 'deleted'
    ORDER BY r.delivered_at, r.plan_id LIMIT 100 FOR UPDATE OF s SKIP LOCKED
), released AS (
    UPDATE native_postgres_backup_schedules s SET verification_pending = false
    FROM expired e WHERE s.database_id = e.database_id
    RETURNING e.plan_id, e.error_code
)
UPDATE native_postgres_reviewed_backup_first_runs r
SET state = 'verification_unavailable', completed_at = clock_timestamp(), error_code = e.error_code
FROM released e WHERE r.plan_id = e.plan_id AND r.state = 'awaiting_verification';

-- name: SettleDeletedSourceReviewedBackupFirstRuns :exec
WITH candidate AS (
    SELECT r.plan_id
    FROM native_postgres_reviewed_backup_first_runs r
    JOIN managed_postgres_databases d ON d.id = r.database_id
    WHERE d.state = 'deleted' AND r.state IN ('scheduled', 'delivering', 'awaiting_verification')
    ORDER BY r.scheduled_at, r.plan_id LIMIT 100 FOR UPDATE OF r SKIP LOCKED
)
UPDATE native_postgres_reviewed_backup_first_runs r
SET state = CASE WHEN r.state = 'awaiting_verification' THEN 'verification_unavailable' ELSE 'delivery_failed' END,
    completed_at = clock_timestamp(), error_code = 'source_deleted'
FROM candidate c WHERE r.plan_id = c.plan_id;

-- name: ReadEnvironmentPostgresBackupRefreshes :many
SELECT d.id AS database_id,
       d.name AS database_name,
       (d.state = 'ready' AND s.database_id IS NOT NULL AND s.run_id IS NULL) AS can_plan,
       s.next_run_at,
       COALESCE(s.verification_policy_subject <> '', false)::boolean AS verify_after_delivery,
       COALESCE(d.state = 'ready' AND s.run_id IS NULL AND s.retry_at <= s.next_run_at, false)::boolean AS scheduled_start_known,
       active.id AS active_refresh_id,
       r.id AS operation_id,
       CASE WHEN r.state = 'delivering' AND x.state IS DISTINCT FROM 'ready' THEN 'exporting'
            WHEN r.state = 'verifying' AND v.state = 'cleaning_up' THEN 'cleaning_up'
            ELSE COALESCE(r.state, '') END::text AS refresh_state,
       CASE WHEN r.delivered_at IS NOT NULL THEN r.archive_id END::uuid AS archive_id,
       COALESCE(r.error_code, '')::text AS error_code
FROM managed_postgres_databases d
LEFT JOIN native_postgres_backup_schedules s ON s.database_id = d.id
    AND s.owner_id = d.account_id::text AND s.org_id = @org_id
LEFT JOIN native_postgres_backup_refreshes active ON active.database_id = d.id
    AND active.owner_id = d.account_id::text AND active.org_id = @org_id AND active.finished_at IS NULL
LEFT JOIN native_postgres_backup_refreshes r ON r.database_id = d.id
    AND r.owner_id = d.account_id::text AND r.org_id = @org_id
    AND r.id = CASE WHEN d.id = sqlc.narg(follow_database_id)::uuid THEN sqlc.narg(follow_operation_id)::uuid
                    ELSE active.id END
LEFT JOIN native_postgres_exports x ON x.id = r.archive_id AND x.database_id = d.id
    AND x.owner_id = r.owner_id AND x.org_id = r.org_id
    AND (x.expires_at > clock_timestamp()
         OR (x.state = 'ready' AND s.run_id = x.id AND s.run_deadline > clock_timestamp()))
LEFT JOIN native_postgres_backup_verifications v ON v.database_id = d.id AND v.id = r.verification_id
    AND v.owner_id = r.owner_id AND v.org_id = r.org_id
WHERE d.id = ANY(@database_ids::uuid[]) AND COALESCE(d.org_id::text, '') = @org_id;

-- name: ReadNativePostgresScheduledBackupTimings :many
-- Measure from the due time through automatic verification and cleanup.
SELECT s.database_id, ARRAY(
    SELECT EXTRACT(EPOCH FROM v.finished_at - v.scheduled_at)::double precision
    FROM native_postgres_backup_verifications v
    WHERE v.database_id = s.database_id AND v.owner_id = s.owner_id AND v.org_id = s.org_id
      AND v.schedule_configuration_id = s.configuration_id
      AND (v.bucket_account_id, v.bucket_app_id, v.bucket_id) = (s.bucket_account_id, s.bucket_app_id, s.bucket_id)
      AND v.state = 'passed' AND v.scheduled_at >= sqlc.arg(evaluated_at)::timestamptz - interval '30 days'
      AND v.finished_at <= sqlc.arg(evaluated_at)::timestamptz
      AND v.scheduled_at <= v.delivered_at AND v.delivered_at <= v.created_at AND v.created_at < v.finished_at
      AND v.finished_at - v.scheduled_at < interval '24 hours'
    ORDER BY v.finished_at DESC, v.id DESC LIMIT 7
)::double precision[] AS duration_seconds
FROM native_postgres_backup_schedules s
JOIN managed_postgres_databases d ON d.id = s.database_id AND d.account_id::text = s.owner_id
    AND COALESCE(d.org_id::text, '') = s.org_id
WHERE s.database_id = ANY(@database_ids::uuid[]) AND s.org_id = @org_id;

-- name: GetNativePostgresBackupRefreshBatch :one
SELECT * FROM native_postgres_backup_refresh_batches
WHERE id = @id AND environment_id = @environment_id AND owner_id = @owner_id AND org_id = @org_id;

-- name: InsertNativePostgresBackupRefreshBatch :execrows
INSERT INTO native_postgres_backup_refresh_batches (id, environment_id, owner_id, org_id, plan_digest, scope_digest, plan, retry_at)
VALUES (@id, @environment_id, @owner_id, @org_id, @plan_digest, @scope_digest, @plan, sqlc.narg(retry_at))
ON CONFLICT DO NOTHING;

-- name: ListNativePostgresBackupBatchRefreshes :many
SELECT r.* FROM native_postgres_backup_refreshes r
WHERE r.batch_id = @batch_id ORDER BY r.database_id;

-- name: ReadNativePostgresBackupBatchTimings :many
WITH targets AS (
    SELECT unnest(sqlc.arg(database_ids)::uuid[]) AS database_id, unnest(sqlc.arg(operation_ids)::uuid[]) AS operation_id,
           unnest(sqlc.arg(plan_digests)::text[]) AS plan_digest, unnest(sqlc.arg(after_delivery)::boolean[]) AS after_delivery,
           sqlc.arg(evaluated_at)::timestamptz AS evaluated_at, sqlc.arg(org_id)::text AS org_id,
           sqlc.arg(batch_id)::uuid AS batch_id
)
SELECT d.id AS database_id,
       child.created_at AS child_created_at, child.delivered_at AS child_delivered_at,
       ARRAY(
           SELECT EXTRACT(EPOCH FROM history.finished_at -
               CASE WHEN target.after_delivery THEN history.delivered_at ELSE history.created_at END)::double precision
           FROM native_postgres_backup_refreshes history
           WHERE history.database_id = target.database_id AND history.owner_id = d.account_id::text
             AND history.org_id = target.org_id AND history.plan_digest = target.plan_digest
             AND history.id <> target.operation_id AND history.state = 'passed'
             AND history.created_at <= history.delivered_at AND history.delivered_at < history.finished_at
             AND history.created_at >= target.evaluated_at - interval '30 days'
             AND history.finished_at <= target.evaluated_at
           ORDER BY history.finished_at DESC, history.id DESC LIMIT 7
       )::double precision[] AS duration_seconds
FROM targets target
JOIN managed_postgres_databases d ON d.id = target.database_id AND COALESCE(d.org_id::text, '') = target.org_id
LEFT JOIN native_postgres_backup_refreshes child ON child.database_id = target.database_id
    AND child.id = target.operation_id AND child.batch_id = target.batch_id
    AND child.owner_id = d.account_id::text AND child.org_id = target.org_id AND child.plan_digest = target.plan_digest;

-- name: FinishNativePostgresBackupRefreshBatch :exec
UPDATE native_postgres_backup_refresh_batches
SET finished_at = clock_timestamp(), error_code = @error_code
WHERE id = @id AND finished_at IS NULL;

-- name: PruneNativePostgresBackupRefreshBatches :exec
DELETE FROM native_postgres_backup_refresh_batches b
WHERE b.id IN (
    SELECT candidate.id FROM native_postgres_backup_refresh_batches candidate
    WHERE candidate.finished_at < clock_timestamp() - interval '30 days'
       OR (candidate.finished_at IS NULL AND candidate.retry_at IS NULL
           AND candidate.created_at < clock_timestamp() - interval '30 days'
           AND NOT EXISTS (
               SELECT 1 FROM native_postgres_backup_refreshes r
               WHERE r.batch_id = candidate.id AND r.finished_at IS NULL
           ))
    ORDER BY candidate.created_at LIMIT 100 FOR UPDATE SKIP LOCKED
);

-- name: CountNativePostgresRetainedExports :one
SELECT count(*) FROM native_postgres_exports e
LEFT JOIN native_postgres_backup_schedules s ON e.state = 'ready' AND s.database_id = e.database_id
    AND s.run_id = e.id AND s.owner_id = e.owner_id AND s.org_id = e.org_id
WHERE e.owner_id = @owner_id AND e.org_id = @org_id AND greatest(e.expires_at, s.run_deadline) > clock_timestamp();

-- name: LockNativePostgresBackupRefreshBatch :one
SELECT * FROM native_postgres_backup_refresh_batches
WHERE id = @id AND environment_id = @environment_id AND owner_id = @owner_id AND org_id = @org_id
FOR UPDATE;

-- name: ClaimDueNativePostgresBackupRefreshBatch :one
WITH candidate AS (
    SELECT b.id FROM native_postgres_backup_refresh_batches b
    WHERE b.finished_at IS NULL AND b.retry_at <= clock_timestamp()
      AND NOT EXISTS (
        SELECT 1 FROM native_postgres_backup_refreshes r
        WHERE r.batch_id = b.id AND r.finished_at IS NULL
      )
    ORDER BY b.retry_at, b.id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE native_postgres_backup_refresh_batches b
SET retry_at = clock_timestamp() + interval '30 seconds'
FROM candidate WHERE b.id = candidate.id
RETURNING b.*;

-- name: ExpireNativePostgresBackupRefreshBatchAdmission :execrows
-- Start the next item's admission window when the previous refresh finishes.
UPDATE native_postgres_backup_refresh_batches b
SET finished_at = clock_timestamp(), error_code = COALESCE(NULLIF(b.error_code, ''), 'batch_admission_timeout')
WHERE b.id = @id AND b.finished_at IS NULL AND b.retry_at = @claimed_until
  AND b.created_at <= statement_timestamp() - interval '3 hours'
  AND NOT EXISTS (
      SELECT 1 FROM native_postgres_backup_refreshes r
      WHERE r.batch_id = b.id
        AND (r.finished_at IS NULL OR r.finished_at > statement_timestamp() - interval '3 hours')
  );

-- name: RescheduleNativePostgresBackupRefreshBatch :exec
UPDATE native_postgres_backup_refresh_batches
SET retry_at = @next_attempt_at, error_code = @code
WHERE id = @id AND finished_at IS NULL AND retry_at = @claimed_until;
