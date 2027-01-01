-- filename: 20261224201203400_platform_tenant_agent_keys_scope.sql
-- migration-compat: expand
-- ADR-20261222164500 slices 3 and 4: tenant tokens gain the platform_tenant:agents:*
-- scopes. The v4 scope check replaces v3; 20261224201203500 validates it and drops v3.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='platform_tenant_access_tokens'::regclass
        AND conname='platform_tenant_access_tokens_scopes_v4_chk') THEN
        ALTER TABLE platform_tenant_access_tokens ADD CONSTRAINT platform_tenant_access_tokens_scopes_v4_chk
            CHECK (cardinality(scopes) > 0 AND scopes <@ ARRAY['platform_tenant:usage:read', 'platform_tenant:statements:read', 'platform_tenant:activation:read', 'platform_tenant:hostnames:manage', 'platform_tenant:credentials:read', 'platform_tenant:credentials:manage', 'platform_tenant:consumers:manage', 'platform_tenant:invocations:read', 'platform_tenant:invocations:manage', 'platform_tenant:operations:read', 'platform_tenant:operations:manage', 'platform_tenant:events:read', 'platform_tenant:events:manage', 'platform_tenant:stored_workflows:read', 'platform_tenant:stored_workflows:manage', 'platform_tenant:plan:read', 'platform_tenant:plan:manage', 'platform_tenant:health:read', 'platform_tenant:agents:keys', 'platform_tenant:agents:read', 'platform_tenant:agents:run', 'platform_tenant:agents:approve']::text[]) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_tenant_access_tokens DROP CONSTRAINT IF EXISTS platform_tenant_access_tokens_scopes_v4_chk;
