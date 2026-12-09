-- name: ListProjectBackupScheduleIssueCandidates :many
WITH anchor AS (
    SELECT c.id, (c.receipt->>'applied_at')::timestamptz AS applied_at
    FROM native_postgres_backup_schedule_changes c
    WHERE sqlc.narg(after_digest)::bytea IS NOT NULL
      AND c.owner_id = sqlc.arg(owner_id) AND c.org_id = sqlc.arg(organization_id)
      AND c.project_id = sqlc.arg(project_id) AND c.receipt IS NOT NULL
      AND sha256(uuid_send(c.id)) = sqlc.narg(after_digest)::bytea
), current_changes AS (
    SELECT DISTINCT ON (c.database_id) c.id, d.name AS database_name, c.plan, c.receipt, c.environment_ids,
           (c.receipt->>'applied_at')::timestamptz AS applied_at,
           r.state AS first_run_state, coalesce(r.error_code, '') AS first_run_error_code,
           r.configuration_id AS schedule_revision, r.scheduled_at, r.completed_at,
           s.configuration_id AS current_schedule_revision
    FROM native_postgres_backup_schedule_changes c
    JOIN managed_postgres_databases d ON d.id = c.database_id AND d.org_id::text = c.org_id
    JOIN native_postgres_backup_schedules s ON s.database_id = c.database_id AND s.org_id = c.org_id
    JOIN native_postgres_reviewed_backup_first_runs r
      ON r.plan_id = c.id AND r.database_id = c.database_id AND r.configuration_id = s.configuration_id
    WHERE c.owner_id = sqlc.arg(owner_id) AND c.org_id = sqlc.arg(organization_id)
      AND c.project_id = sqlc.arg(project_id) AND c.receipt IS NOT NULL AND d.state <> 'deleted'
    ORDER BY c.database_id, applied_at DESC, c.id DESC
)
SELECT c.database_name, c.plan, c.receipt, c.environment_ids, c.first_run_state, c.first_run_error_code,
       c.schedule_revision, c.scheduled_at, c.completed_at, c.current_schedule_revision
FROM current_changes c
WHERE sqlc.narg(after_digest)::bytea IS NULL OR EXISTS (
    SELECT 1 FROM anchor a WHERE (c.applied_at, c.id) < (a.applied_at, a.id)
)
ORDER BY c.applied_at DESC, c.id DESC
LIMIT sqlc.arg(page_size);
