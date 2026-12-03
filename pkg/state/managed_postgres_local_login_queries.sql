-- ADR-20261203140817: developer-database local logins.

-- name: InsertManagedPostgresLocalLogin :execrows
-- Inserts unless the app already holds @max_live live logins. The app row
-- is locked first, so two concurrent issues cannot both pass the count.
WITH app AS (
    SELECT id FROM apps WHERE id = @app_id AND account_id = @account_id FOR UPDATE
)
INSERT INTO managed_postgres_local_logins
    (id, account_id, database_id, app_id, workspace_id, actor_user_id, state, expires_at, retry_at, created_at)
SELECT @id, @account_id, @database_id, app.id, @workspace_id, sqlc.narg(actor_user_id), 'issuing', @expires_at, @created_at, @created_at
FROM app
WHERE (SELECT count(*) FROM managed_postgres_local_logins l
       WHERE l.account_id = @account_id AND l.app_id = @app_id
         AND l.state <> 'revoked' AND l.expires_at > @created_at) < @max_live::int;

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
