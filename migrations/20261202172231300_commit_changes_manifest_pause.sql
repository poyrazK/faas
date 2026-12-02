-- adr: 20261112140000
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE commit_sources
 ADD COLUMN IF NOT EXISTS changes_manifest_paused boolean DEFAULT false NOT NULL;

-- +goose Down
ALTER TABLE commit_sources DROP COLUMN IF EXISTS changes_manifest_paused;
