-- adr: 20261112140000
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE commit_sources ADD COLUMN IF NOT EXISTS changes_manifest_managed boolean NOT NULL DEFAULT false;
ALTER TABLE deployments ADD COLUMN IF NOT EXISTS commit_changes_intent jsonb,
 ADD COLUMN IF NOT EXISTS commit_changes_reconciled_at timestamptz,
 ADD COLUMN IF NOT EXISTS commit_changes_attempt_at timestamptz;

-- +goose Down
ALTER TABLE deployments DROP COLUMN commit_changes_attempt_at,
 DROP COLUMN commit_changes_reconciled_at, DROP COLUMN commit_changes_intent;
ALTER TABLE commit_sources DROP COLUMN changes_manifest_managed;
