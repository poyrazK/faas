-- name: QueueProjectBackupScheduleFirstRunNotification :exec
INSERT INTO native_postgres_reviewed_backup_notifications (plan_id) VALUES ($1);

-- name: ClaimProjectBackupScheduleFirstRunNotification :one
WITH candidate AS (
    SELECT n.plan_id
    FROM native_postgres_reviewed_backup_notifications n
    JOIN native_postgres_reviewed_backup_first_runs r ON r.plan_id = n.plan_id
    WHERE n.email_status = 'queued' AND n.available_at <= sqlc.arg(now_at)
      AND r.state IN ('verified', 'delivery_failed', 'verification_failed', 'verification_unavailable', 'superseded')
    ORDER BY n.available_at, n.plan_id
    LIMIT 1 FOR UPDATE OF n SKIP LOCKED
)
UPDATE native_postgres_reviewed_backup_notifications n
SET lease_token = sqlc.arg(lease), available_at = sqlc.arg(now_at)::timestamptz + interval '1 minute',
    attempts = least(n.attempts + 1, 7)
FROM candidate WHERE n.plan_id = candidate.plan_id
RETURNING n.plan_id, n.attempts;

-- name: GetProjectBackupScheduleFirstRunNotificationRecipient :one
SELECT c.owner_id, o.id AS organization_id, p.id AS project_id, p.slug AS project_slug,
       (CASE WHEN o.personal_org THEN '' ELSE o.slug END)::text AS organization_slug, a.email::text AS email
FROM native_postgres_reviewed_backup_notifications n
JOIN native_postgres_backup_schedule_changes c ON c.id = n.plan_id
JOIN projects p ON p.id = c.project_id AND p.org_id::text = c.org_id
JOIN orgs o ON o.id = p.org_id
JOIN accounts a ON a.id = CASE WHEN o.personal_org THEN o.personal_owner_account_id ELSE (
    SELECT m.account_id FROM org_memberships m JOIN accounts eligible ON eligible.id = m.account_id
    WHERE m.org_id = o.id AND m.role = 'owner' AND m.removed_at IS NULL
      AND eligible.status IN ('active','past_due') AND eligible.deletion_requested_at IS NULL
      AND eligible.email_verified_at IS NOT NULL
    ORDER BY m.joined_at, m.account_id LIMIT 1
) END
WHERE n.plan_id = sqlc.arg(plan_id) AND n.lease_token = sqlc.arg(lease)
  AND n.email_status = 'queued' AND c.receipt IS NOT NULL
  AND NOT o.deleted_pending AND o.deletion_requested_at IS NULL
  AND a.status IN ('active', 'past_due') AND a.deletion_requested_at IS NULL AND a.email_verified_at IS NOT NULL;

-- name: SettleProjectBackupScheduleFirstRunNotification :exec
UPDATE native_postgres_reviewed_backup_notifications
SET email_status = sqlc.arg(status), lease_token = NULL,
    available_at = sqlc.arg(now_at)::timestamptz + least(attempts, 5) * interval '1 minute',
    sent_at = CASE WHEN sqlc.arg(status)::text = 'sent' THEN sqlc.arg(now_at)::timestamptz END
WHERE plan_id = sqlc.arg(plan_id) AND lease_token = sqlc.arg(lease);
