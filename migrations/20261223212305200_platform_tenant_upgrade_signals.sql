-- filename: 20261223212305200_platform_tenant_upgrade_signals.sql
-- migration-compat: expand
-- ADR-20261223121500 §5: when customer.upgrade_signal was last published for
-- each platform tenant, so it publishes at most once per tenant per UTC day
-- and only after a refusal newer than refused_through, the last one that
-- signal counted.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS platform_tenant_upgrade_signals (
    tenant_id uuid PRIMARY KEY REFERENCES platform_tenants(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    published_at timestamptz NOT NULL,
    refused_through timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS platform_tenant_upgrade_signals_account_idx
    ON platform_tenant_upgrade_signals (account_id);

-- +goose Down
DROP TABLE IF EXISTS platform_tenant_upgrade_signals;
