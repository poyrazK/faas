-- filename: 20261223222439600_agent_customer_starts.sql
-- migration-compat: expand
-- ADR-20261222164500 slice 4: a platform tenant starts runs of agents it is
-- sold, within limits the seller sets.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS customer_started boolean NOT NULL DEFAULT false;

-- The seller's settings for runs customers start: tenant_id null holds the
-- account's, a row with one a customer's own. A null spend limit inherits.
CREATE TABLE IF NOT EXISTS agent_customer_settings (
    id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id               uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    tenant_id                uuid,
    starts_paused            boolean NOT NULL DEFAULT false,
    monthly_spend_millicents bigint CHECK (monthly_spend_millicents BETWEEN 0 AND 1000000000000),
    updated_at               timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_customer_settings_key UNIQUE NULLS NOT DISTINCT (account_id, tenant_id),
    CONSTRAINT agent_customer_settings_tenant_fkey FOREIGN KEY (account_id, tenant_id) REFERENCES platform_tenants(account_id, id) ON DELETE CASCADE
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_customer_settings;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS customer_started;
