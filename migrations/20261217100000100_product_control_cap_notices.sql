-- filename: 20261217100000100_product_control_cap_notices.sql
-- migration-compat: expand
--
-- +goose Up
-- ADR-20261217075549: the first start in a month a plan or key cap refuses
-- records one notice per customer, feature, cap and key; its insert
-- publishes product.cap_reached (20261217100000200). The id is derived
-- from those fields, so a repeat refusal inserts nothing.
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS product_control_cap_notices (
    id uuid PRIMARY KEY CHECK (id <> '00000000-0000-0000-0000-000000000000'),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    tenant_id uuid NOT NULL REFERENCES platform_tenants(id) ON DELETE CASCADE,
    feature text NOT NULL CHECK (feature ~ '^[a-z][a-z0-9-]{0,62}$'),
    kind text NOT NULL CHECK (kind IN ('product_monthly_starts', 'product_usage_limit',
        'product_key_monthly_starts', 'product_key_monthly_units')),
    period text NOT NULL CHECK (period ~ '^[0-9]{4}-[0-9]{2}$'),
    customer_key_id uuid,
    limit_value bigint NOT NULL CHECK (limit_value >= 0),
    created_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(created_at)),
    CHECK ((kind IN ('product_key_monthly_starts', 'product_key_monthly_units')) = (customer_key_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS product_control_cap_notices_customer
ON product_control_cap_notices(account_id, app_id, tenant_id, period);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS product_control_cap_notices;
