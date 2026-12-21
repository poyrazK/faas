-- filename: 20261221110404300_platform_tenant_health_scope.sql
-- migration-compat: expand
-- ADR-20261220191127: tenant tokens gain platform_tenant:health:read. The
-- v3 scope check replaces v2; 20261221110404400 validates it and drops v2.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='platform_tenant_access_tokens'::regclass
        AND conname='platform_tenant_access_tokens_scopes_v3_chk') THEN
        ALTER TABLE platform_tenant_access_tokens ADD CONSTRAINT platform_tenant_access_tokens_scopes_v3_chk
            CHECK (cardinality(scopes) > 0 AND scopes <@ ARRAY['platform_tenant:usage:read', 'platform_tenant:statements:read', 'platform_tenant:activation:read', 'platform_tenant:hostnames:manage', 'platform_tenant:credentials:read', 'platform_tenant:credentials:manage', 'platform_tenant:consumers:manage', 'platform_tenant:invocations:read', 'platform_tenant:invocations:manage', 'platform_tenant:operations:read', 'platform_tenant:operations:manage', 'platform_tenant:events:read', 'platform_tenant:events:manage', 'platform_tenant:stored_workflows:read', 'platform_tenant:stored_workflows:manage', 'platform_tenant:plan:read', 'platform_tenant:plan:manage', 'platform_tenant:health:read']::text[]) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_tenant_access_tokens DROP CONSTRAINT IF EXISTS platform_tenant_access_tokens_scopes_v3_chk;
