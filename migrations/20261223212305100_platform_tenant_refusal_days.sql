-- filename: 20261223212305100_platform_tenant_refusal_days.sql
-- migration-compat: expand
-- ADR-20261223121500: customers who want more than their plan.
-- platform_tenant_refusal_days counts, per platform tenant and UTC day, the
-- requests a gateway refused because the customer had reached what it
-- bought: features its plan does not include, its request budget for the
-- minute or day, or its spend cap. features is every key a feature refusal
-- lacked, sorted, and empty otherwise. plan_from is the start of the plan the
-- customer had when refused (the epoch without one) and limit_value the limit
-- that refused it (0 for features; millicents for a cap), so a plan or limit
-- change starts a new count. Gateways add in batches; rows are kept
-- api.PlatformTenantRefusalDays.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS platform_tenant_refusal_days (
    tenant_id uuid NOT NULL REFERENCES platform_tenants(id) ON DELETE CASCADE,
    day date NOT NULL,
    kind text NOT NULL CONSTRAINT platform_tenant_refusal_days_kind_chk
        CHECK (kind IN ('feature', 'requests_minute', 'requests_day', 'spend_cap')),
    features text[] NOT NULL DEFAULT '{}',
    plan_from timestamptz NOT NULL DEFAULT 'epoch',
    limit_value bigint NOT NULL DEFAULT 0
        CONSTRAINT platform_tenant_refusal_days_limit_chk CHECK (limit_value >= 0),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    refusals bigint NOT NULL CONSTRAINT platform_tenant_refusal_days_refusals_chk CHECK (refusals > 0),
    last_refused_at timestamptz NOT NULL,
    CONSTRAINT platform_tenant_refusal_days_features_chk
        CHECK ((kind = 'feature') = (cardinality(features) > 0)),
    PRIMARY KEY (tenant_id, day, kind, features, plan_from, limit_value)
);
CREATE INDEX IF NOT EXISTS platform_tenant_refusal_days_account_day_idx
    ON platform_tenant_refusal_days (account_id, day);
CREATE INDEX IF NOT EXISTS platform_tenant_refusal_days_day_idx
    ON platform_tenant_refusal_days (day);

-- +goose Down
DROP TABLE IF EXISTS platform_tenant_refusal_days;
