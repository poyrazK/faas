-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE managed_postgres_rehearsal_pull_requests
    ADD COLUMN IF NOT EXISTS attempt_generation bigint NOT NULL DEFAULT 0 CHECK (attempt_generation >= 0);

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE managed_postgres_rehearsal_pull_requests DROP COLUMN IF EXISTS attempt_generation;
