-- filename: 20261222220139060_agent_listings.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3a: agents in other accounts. A listing (by the
-- receiving account) makes one agent app callable from named accounts or
-- from everyone; an allowance (by the calling organization) lets that
-- organization's agents call it, with an approval mode. A cross-account
-- handoff records the receiving account, the listing and allowance that
-- admitted it, and holds that keep it from the receiver until a person
-- approves: 'caller' (allowance approval) and 'receiver' (manual accept).
-- The agent_handoffs columns are in 20261222220139070 and their indexes in
-- 20261222220139080, so no transaction locks more than three tables.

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
    -- Slice 5a-2: an external OAuth issuer whose tokens may call the agent
    -- over A2A. The JWKS URL is discovered when the listing is made.
    oauth_issuer text NOT NULL DEFAULT '' CHECK (char_length(oauth_issuer) <= 512 AND (oauth_issuer = '' OR oauth_issuer ~ '^https://')),
    oauth_audience text NOT NULL DEFAULT '' CHECK (char_length(oauth_audience) <= 256),
    oauth_jwks_url text NOT NULL DEFAULT '' CHECK (char_length(oauth_jwks_url) <= 2048 AND (oauth_jwks_url = '' OR oauth_jwks_url ~ '^https://')),
    CHECK (public OR cardinality(accounts) > 0 OR oauth_issuer <> ''),
    CHECK ((oauth_issuer = '') = (oauth_jwks_url = '') AND (oauth_issuer <> '' OR oauth_audience = ''))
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
