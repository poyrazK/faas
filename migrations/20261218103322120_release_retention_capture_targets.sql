-- filename: 20261217195604124_release_retention_capture_targets.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_recovery_retention_captures
    ADD COLUMN IF NOT EXISTS target jsonb CHECK (jsonb_typeof(target) = 'object');

-- +goose Down
ALTER TABLE release_recovery_retention_captures DROP COLUMN IF EXISTS target;
