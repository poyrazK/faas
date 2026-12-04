-- migration-compat: expand
-- filename: 20261204181835140_release_event_execution_watch_index.sql

-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS event_execution_roots_release_watch_idx;
CREATE INDEX CONCURRENTLY event_execution_roots_release_watch_idx ON event_execution_roots (release_event_watch_id, accepted_at, root_invocation_id)
    WHERE release_event_watch_id IS NOT NULL;
RESET lock_timeout;

RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS event_execution_roots_release_watch_idx;
RESET lock_timeout;
