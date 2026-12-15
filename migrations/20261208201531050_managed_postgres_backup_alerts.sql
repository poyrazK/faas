-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE managed_postgres_recovery_alert_policies
    ADD COLUMN IF NOT EXISTS backup_grace_seconds integer NOT NULL DEFAULT 0
        CHECK (backup_grace_seconds = 0 OR backup_grace_seconds BETWEEN 60 AND 86400);

ALTER TABLE managed_postgres_recovery_alerts
    ADD COLUMN IF NOT EXISTS archive_id uuid,
    DROP CONSTRAINT IF EXISTS managed_postgres_recovery_alerts_condition_check,
    ADD CONSTRAINT managed_postgres_recovery_alerts_condition_check CHECK (
        (condition IN ('failed', 'stale', 'blocked') AND archive_id IS NULL)
        OR (condition IN ('backup_failed', 'backup_overdue', 'backup_cleanup_stalled') AND archive_id IS NOT NULL)
    );

ALTER TABLE native_postgres_backup_verifications ADD COLUMN IF NOT EXISTS cleanup_started_at timestamptz;
UPDATE native_postgres_backup_verifications SET cleanup_started_at = COALESCE(checked_at, clock_timestamp())
WHERE state = 'cleaning_up' AND cleanup_started_at IS NULL;

-- +goose Down
DELETE FROM managed_postgres_recovery_alerts WHERE archive_id IS NOT NULL;
ALTER TABLE managed_postgres_recovery_alerts
    DROP CONSTRAINT managed_postgres_recovery_alerts_condition_check,
    DROP COLUMN archive_id,
    ADD CONSTRAINT managed_postgres_recovery_alerts_condition_check CHECK (condition IN ('failed', 'stale', 'blocked'));
ALTER TABLE managed_postgres_recovery_alert_policies DROP COLUMN backup_grace_seconds;
ALTER TABLE native_postgres_backup_verifications DROP COLUMN cleanup_started_at;
