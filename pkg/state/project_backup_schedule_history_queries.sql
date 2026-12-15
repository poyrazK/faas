-- name: ListProjectBackupScheduleHistory :many
WITH changes AS MATERIALIZED (
    SELECT c.id, c.database_id, d.name AS database_name, c.plan, c.receipt, c.environment_ids,
           (c.receipt->>'applied_at')::timestamptz AS applied_at
    FROM native_postgres_backup_schedule_changes c
    JOIN managed_postgres_databases d ON d.id = c.database_id AND d.org_id::text = c.org_id
    WHERE c.owner_id = sqlc.arg(owner_id) AND c.org_id = sqlc.arg(organization_id)
      AND c.project_id = sqlc.arg(project_id) AND c.receipt IS NOT NULL
      AND (CASE WHEN sqlc.narg(database_id)::uuid IS NOT NULL THEN d.id = sqlc.narg(database_id)::uuid
                ELSE d.name = sqlc.arg(database_name) AND d.state <> 'deleted' END)
), anchor AS (
    SELECT id, database_id, applied_at
    FROM changes WHERE sha256(uuid_send(id)) = sqlc.narg(after_digest)::bytea
), page AS (
    SELECT c.*
    FROM changes c
    WHERE sqlc.narg(after_digest)::bytea IS NULL OR EXISTS (
        SELECT 1 FROM anchor a WHERE a.database_id = c.database_id AND (c.applied_at, c.id) < (a.applied_at, a.id)
    )
    ORDER BY c.applied_at DESC, c.id DESC
    LIMIT sqlc.arg(page_size)
)
SELECT c.database_name, c.plan, c.receipt, c.environment_ids,
       coalesce(r.state, '') AS first_run_state, coalesce(r.error_code, '') AS first_run_error_code,
       r.configuration_id AS schedule_revision, r.scheduled_at, r.completed_at,
       s.configuration_id AS current_schedule_revision
FROM page c
LEFT JOIN native_postgres_reviewed_backup_first_runs r ON r.plan_id = c.id
LEFT JOIN native_postgres_backup_schedules s ON s.database_id = c.database_id AND s.org_id = sqlc.arg(organization_id)
ORDER BY c.applied_at DESC, c.id DESC;
