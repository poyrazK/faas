-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- Retry safely if an interrupted concurrent build left an invalid index.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index
               WHERE indexrelid = to_regclass('deployments_app_commit_history_idx')
                 AND indrelid = 'deployments'::regclass AND NOT indisvalid) THEN
        DROP INDEX deployments_app_commit_history_idx;
    END IF;
END;
$$;
-- +goose StatementEnd

-- lock_timeout also bounds CREATE INDEX CONCURRENTLY's waits for older
-- transactions, so 5s would fail on any long-running query. The build only
-- holds SHARE UPDATE EXCLUSIVE, which blocks no reads or writes; allow a
-- long but bounded wait so a stuck deploy still fails instead of hanging.
SET lock_timeout = '15min';
CREATE INDEX CONCURRENTLY IF NOT EXISTS deployments_app_commit_history_idx
    ON deployments (app_id, commit_sha, created_at DESC, id DESC)
    WHERE commit_sha IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS deployments_app_commit_history_idx;
