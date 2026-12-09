-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE native_postgres_backup_verifications
    ADD COLUMN IF NOT EXISTS started_at timestamptz;

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE native_postgres_backup_verifications
    DROP COLUMN IF EXISTS started_at;
