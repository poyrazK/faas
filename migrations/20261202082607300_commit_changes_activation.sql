-- adr: 20261112140000
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE commit_sources
 ADD COLUMN IF NOT EXISTS changes_pending_install jsonb,
 ADD COLUMN IF NOT EXISTS changes_capture_id uuid;

-- +goose Down
ALTER TABLE commit_sources
 DROP COLUMN changes_capture_id,
 DROP COLUMN changes_pending_install;
