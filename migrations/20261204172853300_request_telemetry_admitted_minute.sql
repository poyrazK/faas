-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE request_telemetry ADD COLUMN IF NOT EXISTS admitted_minute timestamptz;

-- +goose Down
ALTER TABLE request_telemetry DROP COLUMN IF EXISTS admitted_minute;
