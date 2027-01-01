-- filename: 20270101124131100_agent_payment_connections.sql
-- migration-compat: expand
-- ADR-20261231203032 slice 1: wallets that agents pay from.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- A wallet at the customer's own provider. platform_tenant_id is set when the
-- wallet belongs to one of the account's customers. The provider's credential
-- comes with the first real provider (slice 3).
CREATE TABLE IF NOT EXISTS agent_payment_connections (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id         uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    org_id             uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    platform_tenant_id uuid REFERENCES platform_tenants(id) ON DELETE CASCADE,
    provider           text NOT NULL CHECK (provider IN ('fake', 'privy', 'coinbase')),
    wallet_address     text NOT NULL CHECK (char_length(wallet_address) BETWEEN 1 AND 128),
    network            text NOT NULL CHECK (char_length(network) BETWEEN 1 AND 64),
    livemode           boolean NOT NULL,
    state              text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'active', 'paused', 'removed')),
    created_by         uuid,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CHECK (NOT (provider = 'fake' AND livemode))
);
CREATE INDEX IF NOT EXISTS agent_payment_connections_org_idx ON agent_payment_connections (org_id, created_at);
CREATE INDEX IF NOT EXISTS agent_payment_connections_account_idx ON agent_payment_connections (account_id);
CREATE INDEX IF NOT EXISTS agent_payment_connections_tenant_idx ON agent_payment_connections (platform_tenant_id) WHERE platform_tenant_id IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS agent_payment_connections;
