-- filename: 20261210170017100_deployments_built.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
-- ADR-20261209221722 amendment 2: a Compose service other builds read as
-- service:<name> and that never serves ends its deployment as 'built' once
-- its image is built and kept. Nothing images, snapshots, routes or bills it.
-- Widened NOT VALID; 20261210170017200 validates it.
ALTER TABLE deployments DROP CONSTRAINT IF EXISTS deployments_status_check;
ALTER TABLE deployments ADD CONSTRAINT deployments_status_check
  CHECK (status IN ('pending', 'building', 'imaging', 'snapshotting',
                    'live', 'failed', 'superseded', 'cancelled', 'built')) NOT VALID;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE deployments DROP CONSTRAINT IF EXISTS deployments_status_check;
ALTER TABLE deployments ADD CONSTRAINT deployments_status_check
  CHECK (status IN ('pending', 'building', 'imaging', 'snapshotting',
                    'live', 'failed', 'superseded', 'cancelled')) NOT VALID;
-- +goose StatementEnd
