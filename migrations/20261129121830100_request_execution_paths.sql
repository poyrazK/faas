-- filename: 20261129121830100_request_execution_paths.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE request_telemetry
    ADD COLUMN execution_path text NOT NULL DEFAULT '',
    ADD COLUMN execution_wake_id text NOT NULL DEFAULT '',
    ADD COLUMN wake_wait_ms integer NOT NULL DEFAULT 0;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE request_telemetry
    DROP COLUMN wake_wait_ms,
    DROP COLUMN execution_wake_id,
    DROP COLUMN execution_path;
-- +goose StatementEnd
