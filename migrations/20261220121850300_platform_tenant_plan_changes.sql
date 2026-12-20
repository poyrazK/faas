-- filename: 20261220121850300_platform_tenant_plan_changes.sql
-- migration-compat: expand
-- ADR-20261219084814 §2: platform_tenant_plan_changes logs every self-serve
-- plan change and holds a tenant's one pending downgrade until an apid
-- worker applies it at the next UTC month (claimed_at leases the row).

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS platform_tenant_plan_changes (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    tenant_id uuid NOT NULL REFERENCES platform_tenants(id) ON DELETE CASCADE,
    plan_id uuid NOT NULL REFERENCES platform_tenant_plans(id) ON DELETE CASCADE,
    kind text NOT NULL CONSTRAINT platform_tenant_plan_changes_kind_chk CHECK (kind IN ('upgrade', 'downgrade', 'cancel')),
    via text NOT NULL CONSTRAINT platform_tenant_plan_changes_via_chk CHECK (via IN ('api', 'link')),
    status text NOT NULL CONSTRAINT platform_tenant_plan_changes_status_chk CHECK (status IN ('pending', 'applied', 'cancelled')),
    effective_at timestamptz NOT NULL,
    claimed_at timestamptz,
    resolved_at timestamptz,
    created_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT platform_tenant_plan_changes_pending_chk CHECK ((status = 'pending') = (resolved_at IS NULL))
);
-- One pending change per tenant: a later change replaces it.
CREATE UNIQUE INDEX IF NOT EXISTS platform_tenant_plan_changes_pending_uniq
    ON platform_tenant_plan_changes (tenant_id) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS platform_tenant_plan_changes_due_idx
    ON platform_tenant_plan_changes (effective_at) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS platform_tenant_plan_changes_tenant_idx
    ON platform_tenant_plan_changes (tenant_id, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS platform_tenant_plan_changes;
