-- migration-compat: expand
-- filename: 20261201130000000_release_event_execution_recovery.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE event_recovery_jobs ADD COLUMN release_event_window_id uuid;
CREATE INDEX event_recovery_jobs_release_window_idx
    ON event_recovery_jobs(release_event_window_id, created_at DESC, id DESC)
    WHERE release_event_window_id IS NOT NULL;

CREATE TABLE release_event_execution_replay_guards (
    invocation_id uuid PRIMARY KEY REFERENCES invocations(id) ON DELETE CASCADE,
    replay_generation bigint NOT NULL CHECK (replay_generation >= 0),
    restored_window_id uuid NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE release_event_execution_replay_guards;
DROP INDEX event_recovery_jobs_release_window_idx;
ALTER TABLE event_recovery_jobs DROP COLUMN release_event_window_id;
-- +goose StatementEnd
