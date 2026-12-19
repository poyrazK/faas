-- filename: 20261219120000100_agent_listings.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3a: agents in other accounts. A listing (by the
-- receiving account) makes one agent app callable from named accounts or
-- from everyone; an allowance (by the calling organization) lets that
-- organization's agents call it, with an approval mode. A cross-account
-- handoff records the receiving account, the listing and allowance that
-- admitted it, and holds that keep it from the receiver until a person
-- approves: 'caller' (allowance approval) and 'receiver' (manual accept).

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

ALTER TABLE agent_handoffs
    ADD COLUMN IF NOT EXISTS recipient_account_id uuid,
    ADD COLUMN IF NOT EXISTS listing_id uuid,
    ADD COLUMN IF NOT EXISTS allowance_id uuid,
    ADD COLUMN IF NOT EXISTS holds text[] NOT NULL DEFAULT '{}' CHECK (holds <@ ARRAY['caller','receiver']::text[]),
    ADD CONSTRAINT agent_handoffs_cross_account_check
        CHECK ((recipient_account_id IS NULL) = (listing_id IS NULL) AND (listing_id IS NULL) = (allowance_id IS NULL)
               AND (cardinality(holds) = 0 OR recipient_account_id IS NOT NULL));
CREATE INDEX IF NOT EXISTS agent_handoffs_recipient_account_idx ON agent_handoffs (recipient_account_id, created_at)
    WHERE recipient_account_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_handoffs_listing_open_idx ON agent_handoffs (listing_id, account_id)
    WHERE listing_id IS NOT NULL AND finished_at IS NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM agent_handoffs WHERE recipient_account_id IS NOT NULL;
ALTER TABLE agent_handoffs
    DROP CONSTRAINT IF EXISTS agent_handoffs_cross_account_check,
    DROP COLUMN IF EXISTS recipient_account_id,
    DROP COLUMN IF EXISTS listing_id,
    DROP COLUMN IF EXISTS allowance_id,
    DROP COLUMN IF EXISTS holds;
DROP TABLE IF EXISTS agent_allowances;
DROP TABLE IF EXISTS agent_listings;
-- +goose StatementEnd
