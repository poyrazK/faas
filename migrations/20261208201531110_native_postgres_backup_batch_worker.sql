-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE native_postgres_backup_refresh_batches
    ADD COLUMN IF NOT EXISTS retry_at timestamp with time zone;

CREATE INDEX IF NOT EXISTS native_postgres_backup_refresh_batches_due_idx
    ON native_postgres_backup_refresh_batches (retry_at, id)
    WHERE finished_at IS NULL AND retry_at IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE native_postgres_backup_refresh_batches DROP COLUMN retry_at;
