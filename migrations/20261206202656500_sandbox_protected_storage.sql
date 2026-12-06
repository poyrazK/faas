-- filename: 20261206202656500_sandbox_protected_storage.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions
    ADD COLUMN IF NOT EXISTS pinned_registry_rootfs_key text;
ALTER TABLE sandbox_browser_profiles
    ADD COLUMN IF NOT EXISTS requires_app_read boolean NOT NULL DEFAULT false;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_sandbox_boot_artifacts() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM require_retained_layer_artifact(NEW.pinned_template_rootfs_key);
    PERFORM require_retained_layer_artifact(NEW.pinned_registry_rootfs_key);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER sandbox_boot_artifact_guard
    BEFORE INSERT OR UPDATE OF pinned_template_rootfs_key, pinned_registry_rootfs_key ON sandbox_sessions
    FOR EACH ROW EXECUTE FUNCTION guard_sandbox_boot_artifacts();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS sandbox_boot_artifact_guard ON sandbox_sessions;
DROP FUNCTION IF EXISTS guard_sandbox_boot_artifacts();
ALTER TABLE sandbox_browser_profiles DROP COLUMN IF EXISTS requires_app_read;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS pinned_registry_rootfs_key;
