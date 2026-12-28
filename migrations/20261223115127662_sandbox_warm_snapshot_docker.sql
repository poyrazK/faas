-- filename: 20261223115127662_sandbox_warm_snapshot_docker.sql
-- migration-compat: expand
-- ADR-20261207161113 §13: a warm sandbox snapshot captured with the Docker
-- Engine's binaries in its page cache has a slot of its own, which only
-- Docker sessions restore.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_warm_snapshots ADD COLUMN IF NOT EXISTS docker boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE sandbox_warm_snapshots DROP COLUMN IF EXISTS docker;
