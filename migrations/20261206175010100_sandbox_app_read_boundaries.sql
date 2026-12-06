-- filename: 20261206175010100_sandbox_app_read_boundaries.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions
    ADD COLUMN IF NOT EXISTS requires_app_read boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS pinned_template_rootfs_key text,
    ADD COLUMN IF NOT EXISTS pinned_template_start_cmd text,
    ADD COLUMN IF NOT EXISTS pinned_template_ready_cmd text,
    ADD COLUMN IF NOT EXISTS pinned_template_ready_timeout_s integer;
ALTER TABLE sandbox_workspace_snapshots
    ADD COLUMN IF NOT EXISTS requires_app_read boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_workspace_snapshots DROP COLUMN IF EXISTS requires_app_read;
ALTER TABLE sandbox_sessions
    DROP COLUMN IF EXISTS pinned_template_ready_timeout_s,
    DROP COLUMN IF EXISTS pinned_template_ready_cmd,
    DROP COLUMN IF EXISTS pinned_template_start_cmd,
    DROP COLUMN IF EXISTS pinned_template_rootfs_key,
    DROP COLUMN IF EXISTS requires_app_read;
