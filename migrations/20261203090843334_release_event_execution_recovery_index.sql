-- migration-compat: expand
-- filename: 20261203090843334_release_event_execution_recovery_index.sql

-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS event_recovery_jobs_release_window_idx;
CREATE INDEX CONCURRENTLY event_recovery_jobs_release_window_idx
    ON event_recovery_jobs(release_event_window_id, created_at DESC, id DESC)
    WHERE release_event_window_id IS NOT NULL;
RESET lock_timeout;

RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS event_recovery_jobs_release_window_idx;
RESET lock_timeout;
