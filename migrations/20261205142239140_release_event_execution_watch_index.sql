-- migration-compat: expand
-- filename: 20261205142239140_release_event_execution_watch_index.sql

-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'event_execution_roots_release_watch_idx' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX event_execution_roots_release_watch_idx';
 END IF;
END $$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS event_execution_roots_release_watch_idx ON event_execution_roots (release_event_watch_id, accepted_at, root_invocation_id)
    WHERE release_event_watch_id IS NOT NULL;
RESET lock_timeout;

RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS event_execution_roots_release_watch_idx;
RESET lock_timeout;
