-- filename: 20261219120000100_agent_listings.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3a: agents in other accounts. A listing (by the
-- receiving account) makes one agent app callable from named accounts or
-- from everyone; an allowance (by the calling organization) lets that
-- organization's agents call it, with an approval mode. A cross-account
-- handoff records the receiving account, the listing and allowance that
-- admitted it, and holds that keep it from the receiver until a person
-- approves: 'caller' (allowance approval) and 'receiver' (manual accept).
-- The agent_handoffs columns are in 20261219120000110 and their indexes in
-- 20261219120000200, so no transaction locks more than three tables.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_listings (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    skills text[] NOT NULL DEFAULT '{}' CHECK (cardinality(skills) <= 32),
    public boolean NOT NULL DEFAULT false,
    accounts uuid[] NOT NULL DEFAULT '{}' CHECK (cardinality(accounts) <= 100),
    max_concurrent integer NOT NULL DEFAULT 4 CHECK (max_concurrent BETWEEN 1 AND 64),
    manual_accept boolean NOT NULL DEFAULT false,
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    CHECK (public OR cardinality(accounts) > 0)
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_listings_live_idx ON agent_listings (app_id) WHERE revoked_at IS NULL;
CREATE INDEX IF NOT EXISTS agent_listings_account_idx ON agent_listings (account_id, created_at);

CREATE TABLE IF NOT EXISTS agent_allowances (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    listing_id uuid NOT NULL REFERENCES agent_listings(id) ON DELETE CASCADE,
    approval text NOT NULL DEFAULT 'first' CHECK (approval IN ('first','always','never')),
    first_approved_at timestamptz,
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_allowances_live_idx ON agent_allowances (org_id, listing_id) WHERE revoked_at IS NULL;

-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_allowances;
DROP TABLE IF EXISTS agent_listings;
-- +goose StatementEnd
