-- filename: 20261223101301300_platform_tenant_model_keys.sql
-- migration-compat: expand
-- ADR-20261222164500 slice 3: a platform tenant's own provider key, used for
-- its runs of agents offered with model_key customer. apid seals it to the
-- outbound seal domain; only outboundd opens it.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS platform_tenant_model_keys (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id           uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    tenant_id            uuid NOT NULL,
    provider             text NOT NULL CHECK (provider IN ('openai', 'anthropic')),
    authorization_sealed bytea NOT NULL CHECK (octet_length(authorization_sealed) > 0),
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT platform_tenant_model_keys_tenant_provider_key UNIQUE (tenant_id, provider),
    CONSTRAINT platform_tenant_model_keys_tenant_fkey FOREIGN KEY (account_id, tenant_id) REFERENCES platform_tenants(account_id, id) ON DELETE CASCADE
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS platform_tenant_model_keys;
