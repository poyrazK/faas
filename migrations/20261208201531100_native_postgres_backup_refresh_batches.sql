-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS native_postgres_backup_refresh_batches (
    id uuid PRIMARY KEY,
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    owner_id text NOT NULL,
    org_id text NOT NULL,
    plan_digest text NOT NULL,
    scope_digest text NOT NULL,
    plan jsonb NOT NULL,
    created_at timestamp with time zone NOT NULL DEFAULT clock_timestamp(),
    finished_at timestamp with time zone,
    error_code text NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS native_postgres_backup_refresh_batches_environment_idx
    ON native_postgres_backup_refresh_batches (environment_id, created_at);

ALTER TABLE native_postgres_backup_refreshes
    ADD COLUMN IF NOT EXISTS batch_id uuid REFERENCES native_postgres_backup_refresh_batches(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS native_postgres_backup_refresh_batch_idx
    ON native_postgres_backup_refreshes (batch_id) WHERE batch_id IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE native_postgres_backup_refreshes DROP COLUMN batch_id;
DROP TABLE native_postgres_backup_refresh_batches;
