-- filename: 20261208094833200_sandbox_job_history_index.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('sandbox_jobs_history_idx') AND NOT indisvalid
    ) THEN
        DROP INDEX sandbox_jobs_history_idx;
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS sandbox_jobs_history_idx
    ON sandbox_jobs (account_id, created_at DESC, id DESC);

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS sandbox_jobs_history_idx;
