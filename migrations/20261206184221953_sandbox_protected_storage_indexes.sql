-- filename: 20261206184221953_sandbox_protected_storage_indexes.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('sandbox_active_template_rootfs_pin_idx') AND NOT indisvalid) THEN
        DROP INDEX sandbox_active_template_rootfs_pin_idx;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('sandbox_active_registry_rootfs_pin_idx') AND NOT indisvalid) THEN
        DROP INDEX sandbox_active_registry_rootfs_pin_idx;
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS sandbox_active_template_rootfs_pin_idx
    ON sandbox_sessions (pinned_template_rootfs_key)
    WHERE pinned_template_rootfs_key IS NOT NULL AND state NOT IN ('closed', 'failed', 'expired');
CREATE INDEX CONCURRENTLY IF NOT EXISTS sandbox_active_registry_rootfs_pin_idx
    ON sandbox_sessions (pinned_registry_rootfs_key)
    WHERE pinned_registry_rootfs_key IS NOT NULL AND state NOT IN ('closed', 'failed', 'expired');

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS sandbox_active_registry_rootfs_pin_idx;
DROP INDEX CONCURRENTLY IF EXISTS sandbox_active_template_rootfs_pin_idx;
RESET lock_timeout;
