-- ADR-20261204214006: database tasks. apid creates a task; schedd owns its
-- status from 'queued' on.

-- name: InsertPostgresDatabaseTask :one
INSERT INTO postgres_database_tasks (
    account_id, database_id, mode, script_sha256, script_bytes, max_rows,
    timeout_seconds, attach_token_sha256
) VALUES (
    sqlc.arg(account_id), sqlc.arg(database_id), sqlc.arg(mode), sqlc.arg(script_sha256),
    sqlc.arg(script_bytes), sqlc.arg(max_rows), sqlc.arg(timeout_seconds), sqlc.arg(attach_token_sha256)
)
RETURNING *;

-- name: GetPostgresDatabaseTask :one
SELECT * FROM postgres_database_tasks
WHERE account_id = sqlc.arg(account_id)
  AND database_id = sqlc.arg(database_id)
  AND id = sqlc.arg(id);

-- name: LockPostgresDatabaseTaskDatabase :one
-- FOR UPDATE conflicts with the FOR KEY SHARE lock a binding reservation
-- holds on the database row, so a task and a binding of one database are
-- admitted one after the other, never at once.
SELECT state FROM managed_postgres_databases
WHERE id = sqlc.arg(database_id)
FOR UPDATE;

-- name: CountPostgresDatabaseTaskHoldingBindings :one
-- A binding that is provisioning, ready, retiring or deleting holds the
-- database; a failed or deleted one does not.
SELECT count(*) FROM managed_postgres_bindings
WHERE database_id = sqlc.arg(database_id)
  AND state IN ('provisioning', 'ready', 'retiring', 'deleting');
