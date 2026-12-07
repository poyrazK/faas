-- filename: 20261208014200000_sandbox_source_unpacked_size.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_workspace_snapshots
    ADD COLUMN IF NOT EXISTS unpacked_bytes bigint;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_workspace_snapshots DROP COLUMN IF EXISTS unpacked_bytes;
