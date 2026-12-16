-- filename: 20261216163441030_release_database_switch_verification.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_database_switches ADD COLUMN IF NOT EXISTS verification jsonb;

-- Modern rollback health is invisible to the legacy serving verifier.
ALTER TABLE deployment_rollback_operations ADD COLUMN IF NOT EXISTS rollback_health_after timestamptz;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_database_switches DROP COLUMN verification;
ALTER TABLE deployment_rollback_operations DROP COLUMN rollback_health_after;
