-- migration-compat: expand
-- filename: 20261204181835160_release_event_execution_recovery.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE event_recovery_jobs ADD COLUMN IF NOT EXISTS release_event_window_id uuid;

CREATE TABLE IF NOT EXISTS release_event_execution_replay_guards (
    invocation_id uuid PRIMARY KEY REFERENCES invocations(id) ON DELETE CASCADE,
    replay_generation bigint NOT NULL CHECK (replay_generation >= 0),
    restored_window_id uuid NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE release_event_execution_replay_guards;
ALTER TABLE event_recovery_jobs DROP COLUMN release_event_window_id;
-- +goose StatementEnd
