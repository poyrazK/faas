-- ADR-20261218082208: ongoing secret sync from Doppler and 1Password.

-- name: LockSecretSyncOwner :exec
-- Serializes sync creation in one namespace so the sync count limit holds.
SELECT pg_advisory_xact_lock(hashtextextended('secret-syncs:' || sqlc.arg(account_id)::uuid::text, 0));

-- name: CountSecretSyncs :one
SELECT count(*)::bigint FROM secret_syncs WHERE account_id = sqlc.arg(account_id)::uuid;

-- name: InsertSecretSync :one
-- A new sync is first due one interval out: the create runs it itself, with
-- its adopt choice, and the loop must not take it first and run it without.
INSERT INTO secret_syncs (
    account_id, provider, source_ref, target_kind, app_id, scope,
    project_environment_id, secret_group_id, key_prefix, only_keys,
    restart_on_change, token_sealed, interval_seconds, created_by, next_run_at
) VALUES (
    sqlc.arg(account_id)::uuid, sqlc.arg(provider)::text, sqlc.arg(source_ref)::text,
    sqlc.arg(target_kind)::text, sqlc.narg(app_id)::uuid, sqlc.narg(scope)::text,
    sqlc.narg(project_environment_id)::uuid, sqlc.narg(secret_group_id)::uuid,
    sqlc.arg(key_prefix)::text, sqlc.arg(only_keys)::text[],
    sqlc.arg(restart_on_change)::boolean, sqlc.arg(token_sealed)::bytea,
    sqlc.arg(interval_seconds)::integer, sqlc.narg(created_by)::uuid,
    now() + make_interval(secs => sqlc.arg(interval_seconds)::integer)
)
RETURNING *;

-- name: GetSecretSync :one
SELECT * FROM secret_syncs
WHERE account_id = sqlc.arg(account_id)::uuid AND id = sqlc.arg(id)::uuid;

-- name: GetSecretSyncByID :one
-- The unauthenticated provider webhook's lookup; the caller checks the
-- signature before acting.
SELECT * FROM secret_syncs WHERE id = sqlc.arg(id)::uuid;

-- name: SetSecretSyncWebhookSecret :execrows
UPDATE secret_syncs SET
    webhook_secret_sealed = sqlc.arg(webhook_secret_sealed)::bytea,
    updated_at = now()
WHERE account_id = sqlc.arg(account_id)::uuid AND id = sqlc.arg(id)::uuid;

-- name: ListSecretSyncs :many
SELECT * FROM secret_syncs
WHERE account_id = sqlc.arg(account_id)::uuid
ORDER BY created_at, id;

-- name: DeleteSecretSync :execrows
DELETE FROM secret_syncs
WHERE account_id = sqlc.arg(account_id)::uuid AND id = sqlc.arg(id)::uuid;

-- name: SetSecretSyncToken :execrows
UPDATE secret_syncs SET
    token_sealed = sqlc.arg(token_sealed)::bytea,
    status = CASE WHEN status = 'disabled' THEN 'active' ELSE status END,
    next_run_at = CASE WHEN status = 'disabled' THEN now() ELSE next_run_at END,
    failure_notified_at = CASE WHEN status = 'disabled' THEN NULL ELSE failure_notified_at END,
    updated_at = now()
WHERE account_id = sqlc.arg(account_id)::uuid AND id = sqlc.arg(id)::uuid;

-- name: MarkSecretSyncDue :execrows
UPDATE secret_syncs SET
    next_run_at = CASE WHEN status = 'disabled' THEN next_run_at ELSE now() END
WHERE account_id = sqlc.arg(account_id)::uuid AND id = sqlc.arg(id)::uuid;

-- name: ClaimDueSecretSyncs :many
-- Leases up to limit due, enabled syncs whose lease is free or expired. SKIP
-- LOCKED lets several apid instances claim side by side.
UPDATE secret_syncs s SET
    lease_owner = sqlc.arg(owner)::text,
    lease_until = sqlc.arg(lease_until)::timestamptz
WHERE s.id IN (
    SELECT d.id FROM secret_syncs d
    WHERE d.status <> 'disabled'
      AND d.next_run_at <= sqlc.arg(now)::timestamptz
      AND (d.lease_until IS NULL OR d.lease_until <= sqlc.arg(now)::timestamptz)
    ORDER BY d.next_run_at
    LIMIT sqlc.arg(max_rows)::integer
    FOR UPDATE SKIP LOCKED
)
RETURNING s.*;

-- name: LockSecretSyncForRun :one
-- Locks a leased sync while its run is recorded, for the event decision.
SELECT s.status, s.last_error_code, s.source_ref, s.target_kind, s.account_id,
       COALESCE(s.app_id::text, '')::text AS app_id, COALESCE(s.scope, '')::text AS scope,
       COALESCE((SELECT pe.id::text FROM apps a JOIN project_environments pe ON pe.project_id = a.project_id AND pe.slug = s.scope
                 WHERE a.id = s.app_id), '')::text AS environment_id,
       COALESCE(s.project_environment_id::text, '')::text AS project_environment_id,
       COALESCE((SELECT pe.slug FROM project_environments pe WHERE pe.id = s.project_environment_id), '')::text AS project_environment_slug
FROM secret_syncs s
WHERE s.id = sqlc.arg(id)::uuid AND s.lease_owner = sqlc.arg(lease_owner)::text
FOR UPDATE OF s;

-- name: PublishSecretSyncEvent :exec
SELECT publish_platform_event(sqlc.arg(account_id)::uuid, 'gregale.secrets', sqlc.arg(type)::text, sqlc.arg(data)::jsonb,
                              sqlc.narg(environment_id)::uuid, NULLIF(sqlc.arg(producer)::text, ''));

-- name: RecordSecretSyncRun :execrows
UPDATE secret_syncs SET
    status = sqlc.arg(status)::text,
    applied_digest = CASE WHEN sqlc.arg(applied_digest)::text = '' THEN applied_digest ELSE sqlc.arg(applied_digest)::text END,
    last_error_code = sqlc.arg(error_code)::text,
    last_changed_keys = sqlc.arg(changed_keys)::text[],
    last_run_at = sqlc.arg(at)::timestamptz,
    last_success_at = CASE WHEN sqlc.arg(succeeded)::boolean THEN sqlc.arg(at)::timestamptz ELSE last_success_at END,
    failing_since = CASE WHEN sqlc.arg(status)::text = 'failing' THEN COALESCE(failing_since, sqlc.arg(at)::timestamptz) ELSE NULL END,
    failure_notified_at = CASE WHEN sqlc.arg(status)::text IN ('failing', 'disabled') THEN failure_notified_at ELSE NULL END,
    next_run_at = sqlc.arg(next_run_at)::timestamptz,
    lease_owner = NULL,
    lease_until = NULL,
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid AND lease_owner = sqlc.arg(lease_owner)::text;

-- name: ListSecretSyncKeys :many
SELECT key FROM secret_sync_keys WHERE sync_id = sqlc.arg(sync_id)::uuid ORDER BY key;

-- name: ClaimSecretSyncKey :execrows
-- Records that sync_id owns key in target. A key another sync owns in the
-- same target is left alone: zero rows tells the caller.
INSERT INTO secret_sync_keys (sync_id, target, key)
VALUES (sqlc.arg(sync_id)::uuid, sqlc.arg(target)::text, sqlc.arg(key)::text)
ON CONFLICT (target, key) DO UPDATE SET sync_id = secret_sync_keys.sync_id
WHERE secret_sync_keys.sync_id = EXCLUDED.sync_id;

-- name: ReleaseSecretSyncKeys :exec
DELETE FROM secret_sync_keys
WHERE sync_id = sqlc.arg(sync_id)::uuid AND key = ANY(sqlc.arg(keys)::text[]);

-- name: SecretSyncKeyOwners :many
-- Lists the synced keys of one target with the sync that owns each and its
-- source, for the hand-edit refusal and env list's synced_by.
SELECT k.key, k.sync_id, s.source_ref
FROM secret_sync_keys k
JOIN secret_syncs s ON s.id = k.sync_id
WHERE k.target = sqlc.arg(target)::text
ORDER BY k.key;

-- name: ClaimSecretSync :one
-- Leases one sync for a run asked for by hand, if its lease is free or
-- expired. No row: missing, another owner's, or leased.
UPDATE secret_syncs SET
    lease_owner = sqlc.arg(owner)::text,
    lease_until = sqlc.arg(lease_until)::timestamptz
WHERE account_id = sqlc.arg(account_id)::uuid AND id = sqlc.arg(id)::uuid
  AND (lease_until IS NULL OR lease_until <= sqlc.arg(now)::timestamptz)
RETURNING *;

-- name: ListSecretSyncFailureNotices :many
-- Syncs whose owner is owed the one failure email (ADR-20261218082208 §6):
-- disabled, or failing since before failing_before, and not yet mailed for
-- this failure. Paged by id.
SELECT * FROM secret_syncs
WHERE failure_notified_at IS NULL
  AND (status = 'disabled' OR (status = 'failing' AND failing_since <= sqlc.arg(failing_before)::timestamptz))
  AND id > sqlc.arg(after)::uuid
ORDER BY id
LIMIT sqlc.arg(page_limit)::int;

-- name: ClaimSecretSyncFailureNotice :execrows
-- Claims the failure email so one apid sends it once; zero rows means it was
-- already claimed or the sync recovered.
UPDATE secret_syncs SET failure_notified_at = sqlc.arg(at)::timestamptz
WHERE id = sqlc.arg(id)::uuid AND failure_notified_at IS NULL
  AND (status = 'disabled' OR (status = 'failing' AND failing_since <= sqlc.arg(failing_before)::timestamptz));

-- name: ReleaseSecretSyncFailureNotice :exec
-- Gives a claim back after a failed send, so the next pass retries it.
UPDATE secret_syncs SET failure_notified_at = NULL
WHERE id = sqlc.arg(id)::uuid AND failure_notified_at = sqlc.arg(at)::timestamptz;
