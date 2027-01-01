-- filename: 20261227225632200_sandbox_protected_save_tenants.sql
-- migration-compat: expand
-- ADR-20261225075804 §2: the platform tenant whose sessions saved an
-- app-protected snapshot or profile. Only that tenant's sessions, and the
-- account's own, use it.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_workspace_snapshots ADD COLUMN IF NOT EXISTS app_read_tenant_id uuid;
ALTER TABLE sandbox_browser_profiles ADD COLUMN IF NOT EXISTS app_read_tenant_id uuid;

-- +goose Down
ALTER TABLE sandbox_browser_profiles DROP COLUMN IF EXISTS app_read_tenant_id;
ALTER TABLE sandbox_workspace_snapshots DROP COLUMN IF EXISTS app_read_tenant_id;
