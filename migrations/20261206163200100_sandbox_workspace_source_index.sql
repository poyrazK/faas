-- filename: 20261206163200100_sandbox_workspace_source_index.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('sandbox_workspace_sources_digest_idx') AND NOT indisvalid
    ) THEN
        DROP INDEX sandbox_workspace_sources_digest_idx;
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS sandbox_workspace_sources_digest_idx
    ON sandbox_workspace_snapshots (account_id, sha256)
    WHERE sandbox_id = '00000000-0000-0000-0000-000000000000'::uuid AND delete_requested_at IS NULL;

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS sandbox_workspace_sources_digest_idx;
RESET lock_timeout;
