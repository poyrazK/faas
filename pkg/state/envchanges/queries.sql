-- name: InsertChange :one
INSERT INTO environment_changes (
    id, account_id, project_id, environment_id, kind, app_id, deployment_id, summary,
    requested_by_account_id, requested_by_principal, expires_at, created_at
) VALUES (
    sqlc.arg(id), sqlc.arg(account_id), sqlc.arg(project_id), sqlc.arg(environment_id), sqlc.arg(kind),
    sqlc.narg(app_id), sqlc.narg(deployment_id), sqlc.arg(summary), sqlc.narg(requested_by_account_id),
    sqlc.arg(requested_by_principal), sqlc.arg(expires_at), sqlc.arg(created_at)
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

-- name: LiveChangeForDeployment :one
-- The pending or approved change that holds a staged release.
SELECT * FROM environment_changes
WHERE deployment_id = $1 AND state IN ('pending', 'approved')
ORDER BY created_at DESC
LIMIT 1;
