-- filename: 20261228004452200_sandbox_fork_volumes_index.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20261227150000 §4: a fork's private volumes, the volumes waiting for a
-- copy, and the versions still uploading, each looked up by a sweep or claim.
-- A cancelled build can leave an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS sandbox_named_volumes_private;
CREATE INDEX CONCURRENTLY sandbox_named_volumes_private
    ON sandbox_named_volumes (private_session_id)
    WHERE private_session_id IS NOT NULL AND deleted_at IS NULL;
DROP INDEX CONCURRENTLY IF EXISTS sandbox_named_volumes_copying;
CREATE INDEX CONCURRENTLY sandbox_named_volumes_copying
    ON sandbox_named_volumes (copy_from_version_id)
    WHERE copy_from_version_id IS NOT NULL AND deleted_at IS NULL;
DROP INDEX CONCURRENTLY IF EXISTS sandbox_named_volume_versions_uploading;
CREATE INDEX CONCURRENTLY sandbox_named_volume_versions_uploading
    ON sandbox_named_volume_versions (created_at)
    WHERE state = 'uploading';

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS sandbox_named_volume_versions_uploading;
DROP INDEX CONCURRENTLY IF EXISTS sandbox_named_volumes_copying;
DROP INDEX CONCURRENTLY IF EXISTS sandbox_named_volumes_private;
