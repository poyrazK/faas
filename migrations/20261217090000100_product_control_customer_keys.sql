-- filename: 20261217090000100_product_control_customer_keys.sql
-- migration-compat: expand
--
-- +goose Up
-- ADR-20261216185411: a product customer workspace's API keys. Only the
-- public prefix and the SHA-256 of the credential are kept. A receipt names
-- the key that started its run; the column is nullable and has no default,
-- so adding it rewrites nothing.
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS product_control_customer_keys (
    id uuid PRIMARY KEY CHECK (id <> '00000000-0000-0000-0000-000000000000'),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    tenant_id uuid NOT NULL REFERENCES platform_tenants(id) ON DELETE CASCADE,
    auth_app_id uuid NOT NULL CHECK (auth_app_id <> '00000000-0000-0000-0000-000000000000'),
    auth_organization_id uuid NOT NULL CHECK (auth_organization_id <> '00000000-0000-0000-0000-000000000000'),
    prefix text NOT NULL UNIQUE CHECK (prefix ~ '^gpk_[0-9a-f]{8}$'),
    secret_hash text NOT NULL CHECK (secret_hash ~ '^[0-9a-f]{64}$'),
    name text NOT NULL CHECK (octet_length(name) BETWEEN 1 AND 64),
    permissions text[] NOT NULL CHECK (cardinality(permissions) BETWEEN 1 AND 3
        AND permissions <@ ARRAY['work:read', 'work:run', 'billing:read']::text[]),
    features text[] NOT NULL DEFAULT '{}' CHECK (cardinality(features) <= 32),
    monthly_starts bigint CHECK (monthly_starts BETWEEN 1 AND 1000000),
    monthly_units bigint CHECK (monthly_units BETWEEN 1 AND 1000000000),
    creator_actor_id text NOT NULL CHECK (octet_length(creator_actor_id) BETWEEN 1 AND 128),
    creator_role text NOT NULL CHECK (creator_role ~ '^[a-z][a-z0-9_-]*$' AND octet_length(creator_role) <= 64),
    replaces_key_id uuid REFERENCES product_control_customer_keys(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL CHECK (isfinite(created_at)),
    expires_at timestamptz NOT NULL CHECK (isfinite(expires_at) AND expires_at > created_at
        AND expires_at <= created_at + interval '366 days'),
    last_used_at timestamptz CHECK (last_used_at IS NULL OR isfinite(last_used_at)),
    revoked_at timestamptz CHECK (revoked_at IS NULL OR isfinite(revoked_at)),
    revoked_by text CHECK (revoked_by IN ('customer', 'owner')),
    CHECK ((revoked_at IS NULL) = (revoked_by IS NULL))
);
CREATE INDEX IF NOT EXISTS product_control_customer_keys_workspace
ON product_control_customer_keys(account_id, app_id, tenant_id, created_at DESC, id DESC);
ALTER TABLE product_control_receipts ADD COLUMN IF NOT EXISTS customer_key_id uuid;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE product_control_receipts DROP COLUMN IF EXISTS customer_key_id;
DROP TABLE IF EXISTS product_control_customer_keys;
