-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE native_postgres_backup_schedules
    ADD COLUMN IF NOT EXISTS last_scheduled_archive_key text,
    ADD COLUMN IF NOT EXISTS last_scheduled_at timestamptz,
    ADD COLUMN IF NOT EXISTS last_scheduled_configuration_id uuid;

ALTER TABLE native_postgres_backup_verifications
    ADD COLUMN IF NOT EXISTS scheduled_at timestamptz,
    ADD COLUMN IF NOT EXISTS schedule_configuration_id uuid;

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE native_postgres_backup_verifications
    DROP COLUMN IF EXISTS schedule_configuration_id,
    DROP COLUMN IF EXISTS scheduled_at;

ALTER TABLE native_postgres_backup_schedules
    DROP COLUMN IF EXISTS last_scheduled_configuration_id,
    DROP COLUMN IF EXISTS last_scheduled_at,
    DROP COLUMN IF EXISTS last_scheduled_archive_key;
