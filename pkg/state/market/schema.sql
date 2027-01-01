-- Compile-time projection of migration 20261227083456100 and of the columns
-- read from accounts, apps, orgs, invocations, the agent tables and the AI gateway's spend. It never runs against a database.
CREATE TABLE accounts (id uuid PRIMARY KEY);
CREATE TABLE apps (id uuid PRIMARY KEY, account_id uuid NOT NULL, slug text NOT NULL, status text NOT NULL, route_of_app_id uuid);
CREATE TABLE orgs (id uuid PRIMARY KEY, personal_org boolean NOT NULL, personal_owner_account_id uuid);
CREATE TABLE org_memberships (org_id uuid NOT NULL, account_id uuid NOT NULL, removed_at timestamptz);
CREATE TABLE deployments (id uuid PRIMARY KEY, app_id uuid NOT NULL, status text NOT NULL, scope text NOT NULL, traffic_percent integer NOT NULL, created_at timestamptz NOT NULL, deleted_at timestamptz);
CREATE TABLE agent_cards (deployment_id uuid PRIMARY KEY, card jsonb NOT NULL);
CREATE TABLE agent_listings (id uuid PRIMARY KEY, account_id uuid NOT NULL, app_id uuid NOT NULL, skills text[] NOT NULL, public boolean NOT NULL, accounts uuid[] NOT NULL, revoked_at timestamptz);
CREATE TABLE agent_allowances (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL, org_id uuid NOT NULL, listing_id uuid NOT NULL, approval text NOT NULL, created_by uuid, revoked_at timestamptz);
CREATE TABLE agent_handoffs (id uuid PRIMARY KEY, state text NOT NULL, recipient_app text NOT NULL, finished_at timestamptz);
CREATE TABLE agent_mission_threads (mission_id uuid NOT NULL, app_id uuid NOT NULL, handoff_id uuid);
CREATE TABLE agent_mission_work (mission_id uuid NOT NULL, app text NOT NULL, state text NOT NULL, market_call_id uuid, max_millicents bigint NOT NULL);
CREATE TABLE agent_missions (id uuid PRIMARY KEY, account_id uuid NOT NULL);
CREATE TABLE invocations (id uuid PRIMARY KEY, state text NOT NULL, result jsonb, completed_at timestamptz);
CREATE TABLE outbound_integrations (id uuid PRIMARY KEY, account_id uuid NOT NULL);
CREATE TABLE outbound_ai_usage_daily (integration_id uuid NOT NULL, usage_date date NOT NULL, caller text NOT NULL, cost_millicents bigint NOT NULL);
CREATE TABLE outbound_ai_tag_usage_daily (integration_id uuid NOT NULL, usage_date date NOT NULL, tag text NOT NULL, cost_millicents bigint NOT NULL);
CREATE TABLE IF NOT EXISTS market_publishers (
    account_id   uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    handle       text NOT NULL UNIQUE CHECK (handle ~ '^[a-z][a-z0-9-]{1,38}$'),
    display_name text NOT NULL CHECK (char_length(display_name) BETWEEN 1 AND 100),
    created_at   timestamptz NOT NULL DEFAULT now()
);

-- A listing whose app is gone keeps its row for the calls and charges that
-- name it, and can no longer be called.
CREATE TABLE IF NOT EXISTS market_listings (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id    uuid NOT NULL REFERENCES market_publishers(account_id) ON DELETE CASCADE,
    app_id        uuid REFERENCES apps(id) ON DELETE SET NULL,
    name          text NOT NULL CHECK (name ~ '^[a-z][a-z0-9-]{1,62}$'),
    kind          text NOT NULL CHECK (kind IN ('route', 'mcp', 'agent')),
    state         text NOT NULL DEFAULT 'published' CHECK (state IN ('published', 'unpublished', 'suspended')),
    state_reason  text NOT NULL DEFAULT '' CHECK (char_length(state_reason) <= 200),
    revision      integer NOT NULL DEFAULT 1 CHECK (revision >= 1),
    price_revision integer NOT NULL DEFAULT 1 CHECK (price_revision >= 1),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, name)
);
CREATE INDEX IF NOT EXISTS market_listings_app_idx ON market_listings (app_id) WHERE app_id IS NOT NULL;

-- What a listing says and where its calls go. Never updated.
CREATE TABLE IF NOT EXISTS market_listing_revisions (
    listing_id  uuid NOT NULL REFERENCES market_listings(id) ON DELETE CASCADE,
    revision    integer NOT NULL CHECK (revision >= 1),
    content     jsonb NOT NULL CHECK (jsonb_typeof(content) = 'object' AND octet_length(content::text) <= 131072),
    created_by  uuid,
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (listing_id, revision)
);

-- What a listing costs. Buyers who already use it pay a price from
-- existing_from; NULL means a later price replaced it before it took effect.
CREATE TABLE IF NOT EXISTS market_price_revisions (
    listing_id        uuid NOT NULL REFERENCES market_listings(id) ON DELETE CASCADE,
    revision          integer NOT NULL CHECK (revision >= 1),
    price             jsonb NOT NULL CHECK (jsonb_typeof(price) = 'object' AND octet_length(price::text) <= 16384),
    fee_basis_points  integer NOT NULL CHECK (fee_basis_points BETWEEN 0 AND 10000),
    existing_from     timestamptz,
    created_by        uuid,
    created_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (listing_id, revision)
);

CREATE TABLE IF NOT EXISTS market_subscriptions (
    id                        uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    listing_id                uuid NOT NULL REFERENCES market_listings(id) ON DELETE CASCADE,
    buyer_account_id          uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    buyer_org_id              uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    -- The price in force when the buyer joined; an older one is never charged.
    joined_price_revision     integer NOT NULL CHECK (joined_price_revision >= 1),
    monthly_limit_millicents  bigint NOT NULL CHECK (monthly_limit_millicents >= 0),
    created_by                uuid,
    created_at                timestamptz NOT NULL DEFAULT now(),
    ended_at                  timestamptz,
    -- An agent service: the agent allowance that enabling it created. It ends
    -- with the last subscription that names it.
    allowance_id              uuid
);
CREATE UNIQUE INDEX IF NOT EXISTS market_subscriptions_live_idx ON market_subscriptions (buyer_org_id, listing_id) WHERE ended_at IS NULL;
CREATE INDEX IF NOT EXISTS market_subscriptions_listing_idx ON market_subscriptions (listing_id);
CREATE INDEX IF NOT EXISTS market_subscriptions_account_idx ON market_subscriptions (buyer_account_id, created_at);

-- A month's spend of one subscription. Reservations count against the
-- limit, so calls that run in parallel cannot pass it.
CREATE TABLE IF NOT EXISTS market_subscription_months (
    subscription_id      uuid NOT NULL REFERENCES market_subscriptions(id) ON DELETE CASCADE,
    month                date NOT NULL CHECK (extract(day FROM month) = 1),
    reserved_millicents  bigint NOT NULL DEFAULT 0 CHECK (reserved_millicents >= 0),
    charged_millicents   bigint NOT NULL DEFAULT 0 CHECK (charged_millicents >= 0),
    PRIMARY KEY (subscription_id, month)
);

-- A buyer's prepaid balance, across its subscriptions.
CREATE TABLE IF NOT EXISTS market_balances (
    account_id           uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    balance_millicents   bigint NOT NULL DEFAULT 0,
    reserved_millicents  bigint NOT NULL DEFAULT 0 CHECK (reserved_millicents >= 0),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    CHECK (balance_millicents >= reserved_millicents)
);

-- Calls and ledger rows are financial records. They have no foreign keys, so
-- they outlive the app, the listing, the subscription and the accounts.
CREATE TABLE IF NOT EXISTS market_calls (
    id                    uuid PRIMARY KEY,
    subscription_id       uuid NOT NULL,
    listing_id            uuid NOT NULL,
    buyer_account_id      uuid NOT NULL,
    publisher_account_id  uuid NOT NULL,
    listing_revision      integer NOT NULL CHECK (listing_revision >= 1),
    price_revision        integer NOT NULL CHECK (price_revision >= 1),
    fee_basis_points      integer NOT NULL CHECK (fee_basis_points BETWEEN 0 AND 10000),
    tool                  text NOT NULL DEFAULT '' CHECK (char_length(tool) <= 128),
    month                 date NOT NULL CHECK (extract(day FROM month) = 1),
    state                 text NOT NULL DEFAULT 'reserved' CHECK (state IN ('reserved', 'charged', 'free', 'refunded')),
    outcome               text NOT NULL DEFAULT '' CHECK (outcome IN ('', 'succeeded', 'failed', 'platform', 'disconnected', 'expired')),
    reserved_millicents   bigint NOT NULL CHECK (reserved_millicents >= 0),
    charged_millicents    bigint NOT NULL DEFAULT 0 CHECK (charged_millicents >= 0),
    units                 bigint NOT NULL DEFAULT 0 CHECK (units >= 0),
    metered               boolean NOT NULL DEFAULT false,
    created_at            timestamptz NOT NULL DEFAULT now(),
    expires_at            timestamptz NOT NULL,
    settled_at            timestamptz,
    CHECK (charged_millicents <= reserved_millicents),
    CHECK ((state = 'reserved') = (settled_at IS NULL)),
    CHECK ((state = 'reserved') = (outcome = '')),
    CHECK (state IN ('charged', 'refunded') OR charged_millicents = 0)
);
CREATE INDEX IF NOT EXISTS market_calls_open_idx ON market_calls (expires_at) WHERE state = 'reserved';
CREATE INDEX IF NOT EXISTS market_calls_subscription_idx ON market_calls (subscription_id, created_at DESC);
CREATE INDEX IF NOT EXISTS market_calls_listing_idx ON market_calls (listing_id, created_at DESC);

-- The background job behind a call to an async route. The job's final state
-- settles the call. A job's row is deleted before its call's, so this one
-- names it without a foreign key. meters is what the app reported.
CREATE TABLE IF NOT EXISTS market_call_jobs (
    call_id        uuid PRIMARY KEY REFERENCES market_calls(id) ON DELETE CASCADE,
    invocation_id  uuid NOT NULL UNIQUE,
    meters         jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(meters) = 'object' AND octet_length(meters::text) <= 4096),
    created_at     timestamptz NOT NULL DEFAULT now()
);

-- One row per movement of money. The row sums to zero across the buyer's
-- balance, the publisher's earnings, Gregale's fee and issued credit.
CREATE TABLE IF NOT EXISTS market_ledger_entries (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    kind                  text NOT NULL CHECK (kind IN ('credit', 'charge', 'refund')),
    call_id               uuid,
    listing_id            uuid,
    buyer_account_id      uuid NOT NULL,
    publisher_account_id  uuid,
    buyer_millicents      bigint NOT NULL,
    publisher_millicents  bigint NOT NULL DEFAULT 0,
    fee_millicents        bigint NOT NULL DEFAULT 0,
    credit_millicents     bigint NOT NULL DEFAULT 0,
    -- Test money only. Real money needs its own ADR and a migration that
    -- drops this CHECK, so no setting can turn a test balance into money.
    livemode              boolean NOT NULL DEFAULT false CONSTRAINT market_ledger_test_money_chk CHECK (NOT livemode),
    reason                text NOT NULL DEFAULT '' CHECK (char_length(reason) <= 200),
    created_by            uuid,
    created_at            timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT market_ledger_zero_sum_chk CHECK (buyer_millicents + publisher_millicents + fee_millicents + credit_millicents = 0),
    CONSTRAINT market_ledger_shape_chk CHECK (
        CASE kind
        WHEN 'credit' THEN call_id IS NULL AND publisher_account_id IS NULL AND buyer_millicents > 0
            AND publisher_millicents = 0 AND fee_millicents = 0
        WHEN 'charge' THEN call_id IS NOT NULL AND listing_id IS NOT NULL AND publisher_account_id IS NOT NULL
            AND buyer_millicents < 0 AND publisher_millicents >= 0 AND fee_millicents >= 0 AND credit_millicents = 0
        ELSE call_id IS NOT NULL AND listing_id IS NOT NULL AND publisher_account_id IS NOT NULL
            AND buyer_millicents > 0 AND publisher_millicents <= 0 AND fee_millicents <= 0 AND credit_millicents = 0
        END)
);
CREATE UNIQUE INDEX IF NOT EXISTS market_ledger_call_idx ON market_ledger_entries (call_id, kind) WHERE call_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS market_ledger_buyer_idx ON market_ledger_entries (buyer_account_id, created_at DESC);
CREATE INDEX IF NOT EXISTS market_ledger_publisher_idx ON market_ledger_entries (publisher_account_id, created_at DESC) WHERE publisher_account_id IS NOT NULL;
