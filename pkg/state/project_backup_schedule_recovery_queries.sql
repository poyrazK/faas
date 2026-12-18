-- name: ReadProjectBackupScheduleRecoveries :many
SELECT c.id AS plan_id, sqlc.embed(f),
       COALESCE(w.app_slug, '')::text AS webhook_app_slug,
       COALESCE(w.app_id::text, '')::text AS webhook_app_id,
       COALESCE(w.webhook_id::text, '')::text AS webhook_id,
       COALESCE(w.delivery_id::text, '')::text AS webhook_delivery_id,
       COALESCE(w.skipped, false)::boolean AS webhook_skipped,
       COALESCE(d.status, '')::text AS webhook_delivery_status,
       COALESCE(d.attempt, 0)::integer AS webhook_attempt, d.delivered_at AS webhook_delivered_at
FROM native_postgres_backup_schedule_changes c
JOIN native_postgres_reviewed_backup_first_runs r ON r.plan_id = c.id
JOIN native_postgres_reviewed_backup_recoveries l ON l.plan_id = r.plan_id
JOIN native_postgres_backup_refreshes f ON (f.database_id, f.id) = (l.database_id, l.operation_id)
  AND f.database_id = c.database_id AND f.configuration_id = r.configuration_id AND f.org_id = c.org_id
LEFT JOIN native_postgres_reviewed_backup_recovery_webhooks w ON w.plan_id = l.plan_id
LEFT JOIN app_webhook_deliveries d ON d.id = w.delivery_id AND d.app_id = w.app_id AND d.webhook_id = w.webhook_id
WHERE c.owner_id = @owner_id AND c.org_id = @org_id AND c.project_id = @project_id
  AND c.id = ANY(@plan_ids::uuid[]);

-- name: LockProjectBackupScheduleRecovery :one
SELECT r.configuration_id, r.state, COALESCE(r.error_code, '')::text AS error_code
FROM native_postgres_backup_schedule_changes c
JOIN native_postgres_reviewed_backup_first_runs r ON r.plan_id = c.id AND r.database_id = c.database_id
WHERE c.id = @plan_id AND c.owner_id = @owner_id AND c.org_id = @org_id
  AND c.project_id = @project_id AND c.database_id = @database_id
  AND r.scheduled_at = (c.receipt->>'next_run_at')::timestamptz
FOR UPDATE OF c;

-- name: InsertProjectBackupScheduleRecovery :exec
INSERT INTO native_postgres_reviewed_backup_recoveries (plan_id, database_id, operation_id)
VALUES (@plan_id, @database_id, @operation_id);

-- name: QueueProjectBackupScheduleRecoveryWebhook :exec
INSERT INTO native_postgres_reviewed_backup_recovery_webhooks (plan_id, app_id, app_slug, webhook_id, receiver_sha256)
VALUES (@plan_id, @app_id, @app_slug, @webhook_id, @receiver_sha256);

-- name: ClaimProjectBackupScheduleRecoveryWebhook :one
SELECT w.plan_id, w.app_id, w.webhook_id, w.receiver_sha256, c.project_id,
       c.org_id::uuid AS organization_id, sqlc.embed(f)
FROM native_postgres_reviewed_backup_recovery_webhooks w
JOIN native_postgres_reviewed_backup_recoveries l ON l.plan_id = w.plan_id
JOIN native_postgres_reviewed_backup_first_runs r ON r.plan_id = l.plan_id AND r.database_id = l.database_id
JOIN native_postgres_backup_schedule_changes c ON c.id = r.plan_id AND c.database_id = r.database_id
JOIN native_postgres_backup_refreshes f ON (f.database_id, f.id) = (l.database_id, l.operation_id)
  AND f.configuration_id = r.configuration_id AND f.org_id = c.org_id
WHERE w.delivery_id IS NULL AND NOT w.skipped AND w.available_at <= $1 AND c.receipt IS NOT NULL
  AND f.finished_at IS NOT NULL
  AND (f.state = 'failed' OR (f.state = 'passed' AND f.verification_id IS NOT NULL AND f.delivered_at IS NOT NULL))
ORDER BY w.available_at, w.plan_id LIMIT 1 FOR UPDATE OF w SKIP LOCKED;

-- name: GetProjectBackupScheduleRecoveryWebhookBinding :one
SELECT w.app_id, w.webhook_id, w.receiver_sha256, c.project_id, c.org_id::uuid AS organization_id
FROM native_postgres_reviewed_backup_recovery_webhooks w
JOIN native_postgres_backup_schedule_changes c ON c.id = w.plan_id
WHERE w.delivery_id = $1;

-- name: MarkProjectBackupScheduleRecoveryWebhookSkipped :exec
UPDATE native_postgres_reviewed_backup_recovery_webhooks SET skipped = true WHERE plan_id = $1;

-- name: RescheduleProjectBackupScheduleRecoveryWebhook :exec
UPDATE native_postgres_reviewed_backup_recovery_webhooks SET available_at = $2 WHERE plan_id = $1;

-- name: RecordProjectBackupScheduleRecoveryWebhookDelivery :exec
UPDATE native_postgres_reviewed_backup_recovery_webhooks SET delivery_id = $2 WHERE plan_id = $1;
