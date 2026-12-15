-- filename: 20261215203801080_object_replication_retry_state.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_work
    ADD COLUMN IF NOT EXISTS confirmed_failures integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS retry_streak integer NOT NULL DEFAULT 0;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_work
    DROP COLUMN IF EXISTS retry_streak,
    DROP COLUMN IF EXISTS confirmed_failures;
