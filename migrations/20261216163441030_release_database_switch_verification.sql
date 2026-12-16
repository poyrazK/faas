-- filename: 20261216163441030_release_database_switch_verification.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_database_switches ADD COLUMN verification jsonb;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_database_switches DROP COLUMN verification;
