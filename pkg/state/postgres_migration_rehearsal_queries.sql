-- name: InsertPostgresMigrationRehearsal :exec
INSERT INTO managed_postgres_migration_rehearsals
    (account_id, app_id, run_id, database_id, source_database_id, base_sha, head_sha, request_sha256, plan,
     status, step, created_at, expires_at, cleanup_after)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'queued','queued',$10,$11,$11)
ON CONFLICT (app_id, run_id) DO NOTHING;

-- name: GetPostgresMigrationRehearsal :one
SELECT * FROM managed_postgres_migration_rehearsals
WHERE account_id=$1 AND app_id=$2 AND run_id=$3;

-- name: LockQueuedPostgresMigrationRehearsal :one
SELECT * FROM managed_postgres_migration_rehearsals
WHERE status='queued' AND expires_at > now() ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED;

-- name: StartPostgresMigrationRehearsal :one
UPDATE managed_postgres_migration_rehearsals
SET status='running', step='provisioning', plan=NULL,
    expires_at=statement_timestamp()+make_interval(secs=>sqlc.arg(execution_seconds)::integer),
    cleanup_after=statement_timestamp()+make_interval(secs=>sqlc.arg(execution_seconds)::integer)
WHERE app_id=sqlc.arg(app_id) AND run_id=sqlc.arg(run_id)
RETURNING expires_at;

-- name: SavePostgresMigrationRehearsal :execrows
UPDATE managed_postgres_migration_rehearsals
SET status=sqlc.arg(status), step=sqlc.arg(step), code=sqlc.arg(code), sqlstate=sqlc.arg(sqlstate),
    base_smoke=sqlc.narg(base_smoke), head_smoke=sqlc.narg(head_smoke),
    tested_postgres_major=sqlc.arg(tested_postgres_major),
    cleanup_after=CASE WHEN sqlc.arg(status) IN ('passed','failed') THEN now() ELSE cleanup_after END
WHERE app_id=sqlc.arg(app_id) AND run_id=sqlc.arg(run_id) AND status='running' AND expires_at > now();

-- name: ClaimPostgresMigrationRehearsalCleanup :one
UPDATE managed_postgres_migration_rehearsals
SET code=CASE WHEN status IN ('queued','running') THEN 'rehearsal_expired' ELSE code END,
    status=CASE WHEN status IN ('queued','running') THEN 'expired' ELSE status END,
    plan=NULL, cleanup_after=now()+interval '1 minute'
WHERE (app_id,run_id) = (SELECT app_id,run_id FROM managed_postgres_migration_rehearsals
    WHERE cleaned_at IS NULL AND cleanup_after <= now()
    ORDER BY cleanup_after LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING *;

-- name: MarkPostgresMigrationRehearsalCleaned :exec
UPDATE managed_postgres_migration_rehearsals SET cleaned_at=now()
WHERE app_id=$1 AND run_id=$2 AND cleaned_at IS NULL;

-- name: PrunePostgresMigrationRehearsals :exec
DELETE FROM managed_postgres_migration_rehearsals WHERE (app_id,run_id) IN
    (SELECT app_id,run_id FROM managed_postgres_migration_rehearsals
     WHERE cleaned_at < now()-interval '14 days' LIMIT 100);

-- name: RotatePostgresMigrationRehearsalDatabase :execrows
UPDATE managed_postgres_migration_rehearsals
SET database_id = sqlc.arg(next_database_id), step = 'provisioning', base_smoke = NULL, head_smoke = NULL
WHERE app_id = sqlc.arg(app_id) AND run_id = sqlc.arg(run_id)
  AND database_id = sqlc.arg(previous_database_id) AND status = 'running' AND expires_at > now();
