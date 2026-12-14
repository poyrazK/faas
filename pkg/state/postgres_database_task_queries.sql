-- ADR-20261204214006: database tasks. apid creates a task; schedd owns its
-- status from 'queued' on.

-- name: InsertPostgresDatabaseTask :one
-- apid issues the task's console login before it records the task, so a
-- task row always carries its sealed login (ADR-20261204214006 §4).
INSERT INTO postgres_database_tasks (
    id, account_id, database_id, mode, script_sha256, script_bytes, max_rows,
    timeout_seconds, attach_token_sha256, credential_ciphertext, login_issued_at
) VALUES (
    sqlc.arg(id), sqlc.arg(account_id), sqlc.arg(database_id), sqlc.arg(mode), sqlc.arg(script_sha256),
    sqlc.arg(script_bytes), sqlc.arg(max_rows), sqlc.arg(timeout_seconds), sqlc.arg(attach_token_sha256),
    sqlc.arg(credential_ciphertext), clock_timestamp()
)
RETURNING *;

-- name: GetPostgresDatabaseTask :one
SELECT * FROM postgres_database_tasks
WHERE account_id = sqlc.arg(account_id)
  AND database_id = sqlc.arg(database_id)
  AND id = sqlc.arg(id);

-- name: LockPostgresDatabaseTaskAccount :one
-- Taken before the database row, in the order the environment-clone path
-- takes them (the account, then its database), so the two cannot deadlock.
-- KEY SHARE is what the task's account foreign key takes anyway.
SELECT id FROM accounts
WHERE id = sqlc.arg(account_id)
FOR KEY SHARE;

-- name: LockPostgresDatabaseTaskDatabase :one
-- FOR UPDATE conflicts with the FOR KEY SHARE lock a binding reservation
-- holds on the database row, so a task and a binding of one database are
-- admitted one after the other, never at once. The account scope means a
-- task can only be recorded against a database of its own account.
SELECT state FROM managed_postgres_databases
WHERE id = sqlc.arg(database_id)
  AND account_id = sqlc.arg(account_id)
FOR UPDATE;

-- name: CountPostgresDatabaseTaskHoldingBindings :one
-- A binding that is provisioning, ready, retiring or deleting holds the
-- database; a failed or deleted one does not.
SELECT count(*) FROM managed_postgres_bindings
WHERE database_id = sqlc.arg(database_id)
  AND state IN ('provisioning', 'ready', 'retiring', 'deleting');

-- name: PostgresDatabaseTaskInProgress :one
-- Read under the database's login lock before a new login is issued: a
-- task in progress holds the login, and a new password would cut it off.
SELECT EXISTS (
    SELECT 1 FROM postgres_database_tasks
    WHERE database_id = sqlc.arg(database_id)
      AND status IN ('queued', 'starting', 'running')
)::boolean;

-- name: ListPostgresDatabaseTaskLoginsToTurnOff :many
-- Ended tasks whose login apid has not yet turned off, oldest first, read in
-- pages after (finished_at, id) by postgres_database_tasks_login_sweep_idx.
SELECT id, account_id, database_id, finished_at FROM postgres_database_tasks
WHERE login_disabled_at IS NULL
  AND status IN ('succeeded', 'failed', 'timed_out', 'cancelled')
  AND (finished_at, id) > (sqlc.arg(after_finished_at)::timestamptz, sqlc.arg(after_id)::uuid)
ORDER BY finished_at, id
LIMIT sqlc.arg(page_size);

-- name: GetPostgresDatabaseTaskLogin :one
-- Read again under the database's login lock. A later task of the same
-- database and mode whose login was issued since replaced this task's
-- password, and now owns turning the login off.
SELECT t.id, t.account_id, t.database_id, t.mode, t.status, t.login_issued_at, t.login_disabled_at,
       EXISTS (
           SELECT 1 FROM postgres_database_tasks later
           WHERE later.database_id = t.database_id
             AND later.mode = t.mode
             AND later.id <> t.id
             AND later.login_issued_at > t.login_issued_at
       )::boolean AS superseded
FROM postgres_database_tasks t
WHERE t.id = sqlc.arg(id);

-- name: MarkPostgresDatabaseTaskLoginOff :execrows
-- The login is off, or another task owns it: drop the sealed login.
UPDATE postgres_database_tasks
SET login_disabled_at = clock_timestamp(),
    credential_ciphertext = NULL,
    updated_at = clock_timestamp()
WHERE id = sqlc.arg(id)
  AND login_disabled_at IS NULL
  AND status IN ('succeeded', 'failed', 'timed_out', 'cancelled');
