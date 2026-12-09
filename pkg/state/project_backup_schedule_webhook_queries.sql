-- name: QueueProjectBackupScheduleFirstRunWebhook :exec
INSERT INTO native_postgres_reviewed_backup_webhooks (plan_id, app_id, webhook_id, receiver_sha256)
VALUES ($1, $2, $3, $4);

-- name: ClaimProjectBackupScheduleFirstRunWebhook :one
SELECT w.plan_id, w.app_id, w.webhook_id, w.receiver_sha256, c.project_id,
       c.owner_id, c.org_id::uuid AS organization_id
FROM native_postgres_reviewed_backup_webhooks w
JOIN native_postgres_reviewed_backup_first_runs r ON r.plan_id = w.plan_id
JOIN native_postgres_backup_schedule_changes c ON c.id = w.plan_id
WHERE w.delivery_id IS NULL AND NOT w.skipped AND w.available_at <= $1 AND c.receipt IS NOT NULL
  AND r.state IN ('verified', 'delivery_failed', 'verification_failed', 'verification_unavailable', 'superseded')
ORDER BY w.available_at, w.plan_id LIMIT 1 FOR UPDATE OF w SKIP LOCKED;

-- name: GetProjectBackupScheduleFirstRunWebhookReceiver :one
SELECT h.account_id, ac.plan AS account_plan, p.slug AS project_slug,
       (CASE WHEN o.personal_org THEN '' ELSE o.slug END)::text AS organization_slug
FROM app_webhooks h
JOIN apps a ON a.id = h.app_id AND a.account_id = h.account_id
JOIN projects p ON p.id = a.project_id AND p.org_id = a.org_id
JOIN orgs o ON o.id = p.org_id
JOIN accounts ac ON ac.id = h.account_id
WHERE h.id = sqlc.arg(webhook_id) AND a.id = sqlc.arg(app_id)
  AND p.id = sqlc.arg(project_id) AND o.id = sqlc.arg(organization_id)
  AND h.scope = 'app' AND h.enabled AND sqlc.arg(event_type)::text = ANY(h.event_filter)
  AND h.delivery_format IN ('json', 'cloudevents')
  AND sha256(convert_to(h.target_url, 'UTF8')) = sqlc.arg(receiver_sha256)::bytea
  AND a.status <> 'deleted' AND a.deleted_at IS NULL
  AND NOT o.deleted_pending AND o.deletion_requested_at IS NULL AND o.status IN ('active', 'past_due')
  AND ac.status IN ('active', 'past_due') AND ac.deletion_requested_at IS NULL AND ac.abuse_hold_at IS NULL
FOR SHARE OF h, a, p, o, ac;

-- name: GetProjectBackupScheduleFirstRunWebhookBinding :one
SELECT w.app_id, w.webhook_id, w.receiver_sha256, c.project_id, c.org_id::uuid AS organization_id
FROM native_postgres_reviewed_backup_webhooks w
JOIN native_postgres_backup_schedule_changes c ON c.id = w.plan_id
WHERE w.delivery_id = $1;

-- name: MarkProjectBackupScheduleFirstRunWebhookSkipped :exec
UPDATE native_postgres_reviewed_backup_webhooks SET skipped = true WHERE plan_id = $1;

-- name: RescheduleProjectBackupScheduleFirstRunWebhook :exec
UPDATE native_postgres_reviewed_backup_webhooks SET available_at = $2 WHERE plan_id = $1;

-- name: RecordProjectBackupScheduleFirstRunWebhookDelivery :exec
UPDATE native_postgres_reviewed_backup_webhooks SET delivery_id = $2 WHERE plan_id = $1;

-- name: QueueProjectBackupScheduleFirstRunOverdueWebhook :exec
INSERT INTO native_postgres_reviewed_backup_overdue_webhooks (plan_id, app_id, webhook_id, receiver_sha256, available_at)
VALUES ($1, $2, $3, $4, $5);

-- name: ClaimProjectBackupScheduleFirstRunOverdueWebhook :one
SELECT w.plan_id, w.app_id, w.webhook_id, w.receiver_sha256, c.project_id,
       c.owner_id, c.org_id::uuid AS organization_id,
       coalesce(s.configuration_id = r.configuration_id, false)::boolean AS revision_active
FROM native_postgres_reviewed_backup_overdue_webhooks w
JOIN native_postgres_reviewed_backup_first_runs r ON r.plan_id = w.plan_id
JOIN native_postgres_backup_schedule_changes c ON c.id = w.plan_id AND c.database_id = r.database_id
LEFT JOIN native_postgres_backup_schedules s ON s.database_id = r.database_id AND s.org_id = c.org_id
WHERE w.delivery_id IS NULL AND NOT w.skipped AND w.available_at <= $1 AND c.receipt IS NOT NULL
ORDER BY w.available_at, w.plan_id LIMIT 1 FOR UPDATE OF w SKIP LOCKED;

-- name: GetProjectBackupScheduleFirstRunOverdueWebhookBinding :one
SELECT w.app_id, w.webhook_id, w.receiver_sha256, c.project_id, c.org_id::uuid AS organization_id
FROM native_postgres_reviewed_backup_overdue_webhooks w
JOIN native_postgres_backup_schedule_changes c ON c.id = w.plan_id
JOIN native_postgres_reviewed_backup_first_runs r ON r.plan_id = c.id AND r.database_id = c.database_id
JOIN native_postgres_backup_schedules s ON s.database_id = r.database_id AND s.org_id = c.org_id
WHERE w.delivery_id = $1 AND s.configuration_id = r.configuration_id
  AND r.scheduled_at = (c.receipt->>'next_run_at')::timestamptz
  AND r.state IN ('scheduled', 'delivering', 'awaiting_verification', 'verifying');

-- name: MarkProjectBackupScheduleFirstRunOverdueWebhookSkipped :exec
UPDATE native_postgres_reviewed_backup_overdue_webhooks SET skipped = true WHERE plan_id = $1;

-- name: RescheduleProjectBackupScheduleFirstRunOverdueWebhook :exec
UPDATE native_postgres_reviewed_backup_overdue_webhooks SET available_at = $2 WHERE plan_id = $1;

-- name: RecordProjectBackupScheduleFirstRunOverdueWebhookDelivery :exec
UPDATE native_postgres_reviewed_backup_overdue_webhooks SET delivery_id = $2 WHERE plan_id = $1;
