-- filename: 20261220121850100_platform_tenant_self_serve_plans.sql
-- migration-compat: expand
-- ADR-20261219084814: platform tenants change their own plan.
-- A plan's self_serve_rank offers it to tenants (null: not offered; higher
-- is bigger). An assignment records who made it. The CHECKs are validated
-- and the rank index built by 20261220121850200.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_tenant_plans ADD COLUMN IF NOT EXISTS self_serve_rank integer;
ALTER TABLE platform_tenant_plan_assignments ADD COLUMN IF NOT EXISTS source text DEFAULT 'owner' NOT NULL;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='platform_tenant_plans'::regclass
        AND conname='platform_tenant_plans_self_serve_rank_chk') THEN
        ALTER TABLE platform_tenant_plans ADD CONSTRAINT platform_tenant_plans_self_serve_rank_chk
            CHECK (self_serve_rank IS NULL OR self_serve_rank BETWEEN 1 AND 20) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='platform_tenant_plan_assignments'::regclass
        AND conname='platform_tenant_plan_assignments_source_chk') THEN
        ALTER TABLE platform_tenant_plan_assignments ADD CONSTRAINT platform_tenant_plan_assignments_source_chk
            CHECK (source IN ('owner', 'self_serve', 'scheduled')) NOT VALID;
    END IF;
    -- Tenant tokens gain platform_tenant:plan:read/manage (§3). The old
    -- check also missed the events and stored workflow scopes the API
    -- already issues; the next migration validates this one and drops it.
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='platform_tenant_access_tokens'::regclass
        AND conname='platform_tenant_access_tokens_scopes_v2_chk') THEN
        ALTER TABLE platform_tenant_access_tokens ADD CONSTRAINT platform_tenant_access_tokens_scopes_v2_chk
            CHECK (cardinality(scopes) > 0 AND scopes <@ ARRAY['platform_tenant:usage:read', 'platform_tenant:statements:read', 'platform_tenant:activation:read', 'platform_tenant:hostnames:manage', 'platform_tenant:credentials:read', 'platform_tenant:credentials:manage', 'platform_tenant:consumers:manage', 'platform_tenant:invocations:read', 'platform_tenant:invocations:manage', 'platform_tenant:operations:read', 'platform_tenant:operations:manage', 'platform_tenant:events:read', 'platform_tenant:events:manage', 'platform_tenant:stored_workflows:read', 'platform_tenant:stored_workflows:manage', 'platform_tenant:plan:read', 'platform_tenant:plan:manage']::text[]) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_tenant_access_tokens DROP CONSTRAINT IF EXISTS platform_tenant_access_tokens_scopes_v2_chk;
ALTER TABLE platform_tenant_plan_assignments DROP CONSTRAINT IF EXISTS platform_tenant_plan_assignments_source_chk;
ALTER TABLE platform_tenant_plan_assignments DROP COLUMN IF EXISTS source;
ALTER TABLE platform_tenant_plans DROP CONSTRAINT IF EXISTS platform_tenant_plans_self_serve_rank_chk;
ALTER TABLE platform_tenant_plans DROP COLUMN IF EXISTS self_serve_rank;
