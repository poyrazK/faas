-- migration-compat: expand
-- filename: 20261130180001000_release_event_recovery_jobs_index.sql
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS event_replay_jobs_release_window_idx;
CREATE INDEX CONCURRENTLY event_replay_jobs_release_window_idx
    ON event_replay_jobs(release_event_window_id, created_at DESC, id DESC)
    WHERE release_event_window_id IS NOT NULL;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS event_replay_jobs_release_window_idx;
RESET lock_timeout;
