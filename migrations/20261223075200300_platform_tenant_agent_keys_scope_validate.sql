-- filename: 20261223075200300_platform_tenant_agent_keys_scope_validate.sql
-- migration-compat: expand
-- ADR-20261222164500 slice 3: validates the v4 tenant token scope check that
-- 20261223075200200 added NOT VALID and drops v3, which it replaces.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE platform_tenant_access_tokens VALIDATE CONSTRAINT platform_tenant_access_tokens_scopes_v4_chk;

ALTER TABLE platform_tenant_access_tokens DROP CONSTRAINT IF EXISTS platform_tenant_access_tokens_scopes_v3_chk;

-- +goose Down
SET lock_timeout = '5s';
-- v3 comes back NOT VALID: tokens with the agent keys scope may exist.
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'platform_tenant_access_tokens'::regclass
      AND conname = 'platform_tenant_access_tokens_scopes_v3_chk') THEN
    ALTER TABLE platform_tenant_access_tokens ADD CONSTRAINT platform_tenant_access_tokens_scopes_v3_chk
        CHECK (cardinality(scopes) > 0 AND scopes <@ ARRAY['platform_tenant:usage:read', 'platform_tenant:statements:read', 'platform_tenant:activation:read', 'platform_tenant:hostnames:manage', 'platform_tenant:credentials:read', 'platform_tenant:credentials:manage', 'platform_tenant:consumers:manage', 'platform_tenant:invocations:read', 'platform_tenant:invocations:manage', 'platform_tenant:operations:read', 'platform_tenant:operations:manage', 'platform_tenant:events:read', 'platform_tenant:events:manage', 'platform_tenant:stored_workflows:read', 'platform_tenant:stored_workflows:manage', 'platform_tenant:plan:read', 'platform_tenant:plan:manage', 'platform_tenant:health:read']::text[]) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd
