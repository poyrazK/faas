-- adr: 20261112140000
-- +goose Up
ALTER TABLE commit_sources
 ADD COLUMN changes_pending_install jsonb,
 ADD COLUMN changes_capture_id uuid;

-- +goose Down
ALTER TABLE commit_sources
 DROP COLUMN changes_capture_id,
 DROP COLUMN changes_pending_install;
