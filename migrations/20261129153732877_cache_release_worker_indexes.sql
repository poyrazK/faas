-- filename: 20261129153732877_cache_release_worker_indexes.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
    -- A failed concurrent build leaves an invalid index. Rebuild it on retry.
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('release_approval_events_cache_due_idx') AND NOT indisvalid) THEN
        EXECUTE 'DROP INDEX release_approval_events_cache_due_idx';
    END IF;
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('release_approval_events_cache_created_idx') AND NOT indisvalid) THEN
        EXECUTE 'DROP INDEX release_approval_events_cache_created_idx';
    END IF;
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('scheduled_cache_candidate_start_due_idx') AND NOT indisvalid) THEN
        EXECUTE 'DROP INDEX scheduled_cache_candidate_start_due_idx';
    END IF;
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('scheduled_cache_prestage_due_idx') AND NOT indisvalid) THEN
        EXECUTE 'DROP INDEX scheduled_cache_prestage_due_idx';
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS release_approval_events_cache_due_idx ON release_approval_events (next_attempt_at) WHERE state = 'cache_pending';
CREATE INDEX CONCURRENTLY IF NOT EXISTS release_approval_events_cache_created_idx ON release_approval_events (created_at)
    WHERE event LIKE 'cache_refresh_failed:%';
CREATE INDEX CONCURRENTLY IF NOT EXISTS scheduled_cache_candidate_start_due_idx ON scheduled_releases (release_at, id)
    WHERE state = 'scheduled' AND cache_start_candidate AND cache_candidate_start = '';
CREATE INDEX CONCURRENTLY IF NOT EXISTS scheduled_cache_prestage_due_idx ON scheduled_releases (release_at, id)
    WHERE state = 'scheduled' AND cache_plan_version <> '' AND cache_prestage_attempt_id IS NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS scheduled_cache_prestage_due_idx;
DROP INDEX CONCURRENTLY IF EXISTS scheduled_cache_candidate_start_due_idx;
DROP INDEX CONCURRENTLY IF EXISTS release_approval_events_cache_created_idx;
DROP INDEX CONCURRENTLY IF EXISTS release_approval_events_cache_due_idx;
RESET lock_timeout;
