-- name: InsertChange :one
INSERT INTO environment_changes (
    id, account_id, project_id, environment_id, kind, app_id, deployment_id, summary,
    requested_by_account_id, requested_by_principal, expires_at, created_at, rollback_deployment_id,
    request_fingerprint
) VALUES (
    sqlc.arg(id), sqlc.arg(account_id), sqlc.arg(project_id), sqlc.arg(environment_id), sqlc.arg(kind),
    sqlc.narg(app_id), sqlc.narg(deployment_id), sqlc.arg(summary), sqlc.narg(requested_by_account_id),
    sqlc.arg(requested_by_principal), sqlc.arg(expires_at), sqlc.arg(created_at), sqlc.narg(rollback_deployment_id),
    sqlc.arg(request_fingerprint)
)
RETURNING *;

-- name: SupersedePendingDeploys :many
-- A newer held deploy of the same app and environment replaces the older
-- pending ones.
UPDATE environment_changes
SET state = 'superseded', decided_at = sqlc.arg(now)::timestamptz
WHERE app_id = sqlc.arg(app_id)::uuid AND environment_id = sqlc.arg(environment_id)::uuid
  AND kind = 'deploy' AND state = 'pending'
RETURNING id;

-- name: SupersedePendingRollbacks :many
-- A newer held rollback of the same app and environment replaces the older
-- pending one.
UPDATE environment_changes
SET state = 'superseded', decided_at = sqlc.arg(now)::timestamptz
WHERE app_id = sqlc.arg(app_id)::uuid AND environment_id = sqlc.arg(environment_id)::uuid
  AND kind = 'rollback' AND state = 'pending'
RETURNING id;

-- name: ApprovedRollback :one
-- The latest approved rollback of an app in an environment to one release.
SELECT * FROM environment_changes
WHERE app_id = sqlc.arg(app_id)::uuid AND environment_id = sqlc.arg(environment_id)::uuid
  AND rollback_deployment_id = sqlc.arg(rollback_deployment_id)::uuid
  AND kind = 'rollback' AND state = 'approved'
ORDER BY decided_at DESC, id DESC
LIMIT 1;

-- name: LatestRequestChange :one
-- The latest held request one requester made with one fingerprint in an
-- environment.
SELECT * FROM environment_changes
WHERE environment_id = sqlc.arg(environment_id)::uuid
  AND requested_by_account_id = sqlc.arg(requested_by_account_id)::uuid
  AND request_fingerprint = sqlc.arg(request_fingerprint)::text AND request_fingerprint <> ''
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- name: UseApprovedChange :one
-- An approved held request or rollback is used once.
UPDATE environment_changes SET applied_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id)::uuid AND state = 'approved' AND kind <> 'deploy' AND applied_at IS NULL
RETURNING *;

-- name: ReleaseApprovedChange :execrows
-- A use whose change did not apply gives the approval back.
UPDATE environment_changes SET applied_at = NULL
WHERE id = sqlc.arg(id)::uuid AND applied_at = sqlc.arg(applied_at)::timestamptz;

-- name: ChangeByID :one
SELECT * FROM environment_changes WHERE id = $1;

-- name: ListChanges :many
-- Held changes of one environment, newest first.
SELECT * FROM environment_changes
WHERE environment_id = sqlc.arg(environment_id)::uuid
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit)::integer;

-- name: DecideChange :one
-- Only a pending change that has not expired can be decided.
UPDATE environment_changes
SET state = sqlc.arg(state)::text, decided_by_account_id = sqlc.narg(decided_by_account_id),
    decided_by_principal = sqlc.arg(decided_by_principal)::text,
    decision_comment = sqlc.arg(decision_comment)::text, decided_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id)::uuid AND state = 'pending' AND expires_at > sqlc.arg(now)::timestamptz
RETURNING *;

-- name: ChangeForDeployment :one
-- The latest change recorded for a staged release, in any state.
SELECT * FROM environment_changes
WHERE deployment_id = $1
ORDER BY created_at DESC
LIMIT 1;

-- name: ChangePolicy :one
-- An environment's own expiry and notification channels for held changes.
SELECT change_ttl_seconds, change_notify_channel_ids FROM project_environments WHERE id = $1;

-- name: SetChangePolicy :one
UPDATE project_environments e
SET change_ttl_seconds = sqlc.narg(ttl_seconds)::integer,
    change_notify_channel_ids = sqlc.arg(channel_ids)::uuid[], updated_at = now()
FROM projects p
WHERE p.id = e.project_id AND p.account_id = sqlc.arg(account_id)::uuid
  AND e.project_id = sqlc.arg(project_id)::uuid AND e.slug = sqlc.arg(slug)::text
RETURNING e.change_ttl_seconds, e.change_notify_channel_ids;

-- name: ClaimExpiredChanges :many
-- Claims pending changes that expired after not_before and whose expiry was
-- not announced yet, oldest first, so each is announced once. Older
-- expiries (from before announcements existed, or a long outage) stay quiet.
UPDATE environment_changes
SET expiry_notified_at = sqlc.arg(now)::timestamptz
WHERE id IN (
    SELECT c.id FROM environment_changes c
    WHERE c.state = 'pending' AND c.expires_at <= sqlc.arg(now)::timestamptz AND c.expiry_notified_at IS NULL
      AND c.expires_at > sqlc.arg(not_before)::timestamptz
    ORDER BY c.expires_at
    LIMIT sqlc.arg(row_limit)::integer
    FOR UPDATE SKIP LOCKED
)
RETURNING *;
