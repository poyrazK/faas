-- ADR-20261203140817: developer-database local logins.

-- name: LockAppForManagedPostgresLocalLogin :one
-- Locks the app row in its own statement, so the count that follows in the
-- same transaction sees every login a concurrent issue committed.
SELECT id FROM apps WHERE id = @app_id AND account_id = @account_id FOR UPDATE;

-- name: CountLiveManagedPostgresLocalLogins :one
SELECT count(*)::int FROM managed_postgres_local_logins
WHERE account_id = @account_id AND app_id = @app_id
  AND state <> 'revoked' AND expires_at > @now;

-- name: InsertManagedPostgresLocalLogin :exec
INSERT INTO managed_postgres_local_logins
    (id, account_id, database_id, app_id, workspace_id, actor_user_id, state, expires_at, retry_at, created_at)
VALUES (@id, @account_id, @database_id, @app_id, @workspace_id, sqlc.narg(actor_user_id), 'issuing', @expires_at, @created_at, @created_at);

-- name: ExtendAppManagedPostgresLocalLogins :exec
-- Moves the expiry of an app's live logins to its renewed lease, never past
-- each login's own maximum lifetime.
UPDATE managed_postgres_local_logins
SET expires_at = LEAST(created_at + make_interval(secs => @max_ttl_seconds::float8), @lease_end::timestamptz)
WHERE account_id = @account_id AND app_id = @app_id
  AND state IN ('issuing', 'open') AND expires_at > @now
  AND LEAST(created_at + make_interval(secs => @max_ttl_seconds::float8), @lease_end::timestamptz) > created_at;

-- name: OpenManagedPostgresLocalLogin :execrows
UPDATE managed_postgres_local_logins SET state = 'open'
WHERE id = @id AND state = 'issuing';

-- name: GetManagedPostgresLocalLogin :one
SELECT * FROM managed_postgres_local_logins WHERE account_id = @account_id AND id = @id;

-- name: RequestManagedPostgresLocalLoginRevoke :one
UPDATE managed_postgres_local_logins
SET state = CASE WHEN state = 'revoked' THEN state ELSE 'revoking' END,
    retry_at = CASE WHEN state = 'revoked' THEN retry_at ELSE @now END
WHERE account_id = @account_id AND id = @id
RETURNING *;

-- name: RequestAppManagedPostgresLocalLoginRevokes :exec
UPDATE managed_postgres_local_logins SET state = 'revoking', retry_at = @now
WHERE account_id = @account_id AND app_id = @app_id AND state <> 'revoked';

-- name: MarkManagedPostgresLocalLoginRevoked :execrows
UPDATE managed_postgres_local_logins SET state = 'revoked', revoked_at = @now
WHERE id = @id;

-- name: DueManagedPostgresLocalLogins :many
SELECT * FROM managed_postgres_local_logins
WHERE state <> 'revoked' AND retry_at <= @now
  AND (state = 'revoking'
       OR (state = 'open' AND expires_at <= @now)
       OR (state = 'issuing' AND created_at <= @issuing_before))
ORDER BY retry_at, id
LIMIT @batch_size;

-- name: RetryManagedPostgresLocalLogin :exec
UPDATE managed_postgres_local_logins SET retry_at = @retry_at WHERE id = @id;
