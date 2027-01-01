-- Compile-time projection of migrations 20261231174926168 and 20261231174926268, and of the columns read
-- from the parent tables. It never runs against a database.
CREATE TABLE accounts (id uuid PRIMARY KEY);
CREATE TABLE orgs (id uuid PRIMARY KEY, personal_org boolean NOT NULL, personal_owner_account_id uuid, deleted_pending boolean NOT NULL);
CREATE TABLE apps (id uuid PRIMARY KEY, org_id uuid);
CREATE TABLE agents (id uuid PRIMARY KEY, app_id uuid, account_id uuid NOT NULL, name text NOT NULL, state text NOT NULL);
CREATE TABLE agent_runs (id uuid PRIMARY KEY, account_id uuid NOT NULL, agent_id uuid NOT NULL, tenant_id uuid, trigger text NOT NULL, state text NOT NULL,
    lease_token text, lease_expires_at timestamptz, cancel_requested_at timestamptz, input_untrusted boolean NOT NULL, github_repository text, outcome_checks_skip text);
CREATE TABLE agent_run_continuations (run_id uuid PRIMARY KEY, from_run_id uuid NOT NULL);
CREATE TABLE agent_run_fanout_members (run_id uuid PRIMARY KEY, fanout_run_id uuid NOT NULL);
CREATE TABLE agent_run_capability_summaries (run_id uuid PRIMARY KEY, taint_source text);
CREATE TABLE platform_tenants (id uuid PRIMARY KEY, account_id uuid NOT NULL);
CREATE TABLE agent_run_approvals (id uuid PRIMARY KEY, run_id uuid NOT NULL, account_id uuid NOT NULL, expires_at timestamptz NOT NULL, released_at timestamptz);
CREATE TABLE agent_run_approval_decisions (approval_id uuid PRIMARY KEY, account_id uuid NOT NULL, decision text NOT NULL);
CREATE TABLE app_webhooks (id uuid PRIMARY KEY, account_id uuid NOT NULL, scope text NOT NULL, enabled boolean NOT NULL, event_filter text[] NOT NULL);
CREATE TABLE app_webhook_deliveries (webhook_id uuid NOT NULL, app_id uuid, account_id uuid NOT NULL, event text NOT NULL, payload jsonb NOT NULL, source_event_id uuid);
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

-- One row per organization, agent and platform tenant that has a policy. A
-- cleared policy keeps its row, so setting it again cannot reset its totals.
CREATE TABLE IF NOT EXISTS agent_purchase_policies (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    -- Who owned the organization's bill when it was set. No foreign key: the
    -- policy of a shared organization outlives a member's account.
    account_id            uuid NOT NULL,
    org_id                uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    agent_id              uuid REFERENCES agents(id) ON DELETE CASCADE,
    platform_tenant_id    uuid REFERENCES platform_tenants(id) ON DELETE CASCADE,
    max_per_purchase_microusd bigint NOT NULL CHECK (max_per_purchase_microusd > 0),
    -- Zero sets no total, which only a narrower policy may do.
    max_per_day_microusd   bigint NOT NULL CHECK (max_per_day_microusd >= 0),
    max_per_month_microusd bigint NOT NULL CHECK (max_per_month_microusd >= 0),
    ask_above_microusd     bigint NOT NULL DEFAULT 0 CHECK (ask_above_microusd >= 0),
    sellers               text[] NOT NULL DEFAULT '{}',
    trust_listed_sellers  boolean NOT NULL DEFAULT false,
    expires_at            timestamptz NOT NULL,
    set_by                uuid,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    cleared_at            timestamptz,
    CHECK (ask_above_microusd <= max_per_purchase_microusd),
    CHECK (agent_id IS NOT NULL OR platform_tenant_id IS NOT NULL OR (max_per_day_microusd > 0 AND max_per_month_microusd > 0)),
    CONSTRAINT agent_purchase_policies_scope_key UNIQUE NULLS NOT DISTINCT (org_id, agent_id, platform_tenant_id)
);
CREATE INDEX IF NOT EXISTS agent_purchase_policies_account_idx ON agent_purchase_policies (account_id);
CREATE INDEX IF NOT EXISTS agent_purchase_policies_agent_idx ON agent_purchase_policies (agent_id) WHERE agent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_purchase_policies_tenant_idx ON agent_purchase_policies (platform_tenant_id) WHERE platform_tenant_id IS NOT NULL;

-- What a policy's purchases hold and spent in one UTC day or month. Holds
-- count against the limit, so runs in parallel cannot pass it.
CREATE TABLE IF NOT EXISTS agent_purchase_totals (
    policy_id         uuid NOT NULL REFERENCES agent_purchase_policies(id) ON DELETE CASCADE,
    period            text NOT NULL CHECK (period IN ('day', 'month')),
    starts_on         date NOT NULL CHECK (period = 'day' OR extract(day FROM starts_on) = 1),
    livemode          boolean NOT NULL,
    reserved_microusd bigint NOT NULL DEFAULT 0 CHECK (reserved_microusd >= 0),
    spent_microusd    bigint NOT NULL DEFAULT 0 CHECK (spent_microusd >= 0),
    PRIMARY KEY (policy_id, period, starts_on, livemode)
);

-- Purchases are financial records. They have no foreign keys, so they outlive
-- the run, the agent, the connection and the account.
CREATE TABLE IF NOT EXISTS agent_purchases (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id         uuid NOT NULL,
    org_id             uuid NOT NULL,
    agent_id           uuid NOT NULL,
    platform_tenant_id uuid,
    connection_id      uuid NOT NULL,
    livemode           boolean NOT NULL,
    run_id             uuid NOT NULL,
    -- The first run of a line of rewinds and continuations.
    lineage_id         uuid NOT NULL,
    fingerprint        text NOT NULL CHECK (fingerprint ~ '^[0-9a-f]{64}$'),
    again              boolean NOT NULL DEFAULT false,
    outside_content    boolean NOT NULL,
    seller             text NOT NULL CHECK (char_length(seller) BETWEEN 1 AND 253),
    method             text NOT NULL CHECK (char_length(method) BETWEEN 1 AND 16),
    url                text NOT NULL CHECK (char_length(url) BETWEEN 1 AND 8192),
    body_sha256        text NOT NULL CHECK (body_sha256 ~ '^[0-9a-f]{64}$'),
    recipient          text NOT NULL CHECK (char_length(recipient) BETWEEN 1 AND 256),
    network            text NOT NULL CHECK (char_length(network) BETWEEN 1 AND 64),
    asset              text NOT NULL CHECK (char_length(asset) BETWEEN 1 AND 128),
    price_microusd     bigint NOT NULL CHECK (price_microusd > 0),
    purpose            text NOT NULL DEFAULT '' CHECK (char_length(purpose) <= 500),
    state              text NOT NULL CHECK (state IN ('awaiting_approval', 'approved', 'reserved', 'signed', 'unknown', 'paid', 'not_paid', 'refused', 'denied', 'expired')),
    -- Why a policy asked or refused.
    reason             text NOT NULL DEFAULT '' CHECK (char_length(reason) <= 64),
    -- The person who approved or denied; empty when the policy allowed it.
    decided_by         uuid,
    decided_at         timestamptz,
    -- The end of the current step: the approval, the reservation, or the time
    -- until which a signed payment can be settled.
    expires_at         timestamptz NOT NULL,
    policy_ids         uuid[] NOT NULL DEFAULT '{}',
    -- The run approval that asks a person about exactly these terms.
    approval_id        uuid,
    -- When an unknown payment was last looked up on its network.
    checked_at         timestamptz,
    reserved_on        date,
    -- Sealed by the caller, and removed once the purchase is settled.
    signed_payment     bytea CHECK (octet_length(signed_payment) BETWEEN 1 AND 16384),
    nonce              text CHECK (char_length(nonce) BETWEEN 1 AND 128),
    transaction        text CHECK (char_length(transaction) <= 256),
    delivered          boolean,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    settled_at         timestamptz,
    CHECK ((signed_payment IS NOT NULL) = (state IN ('signed', 'unknown'))),
    CHECK (state NOT IN ('reserved', 'signed', 'unknown', 'paid', 'not_paid') OR (reserved_on IS NOT NULL AND cardinality(policy_ids) > 0)),
    CHECK ((settled_at IS NOT NULL) = (state IN ('paid', 'not_paid'))),
    CHECK (delivered IS NULL OR state = 'paid')
);
-- One line of runs buys one thing once, unless a person agrees to it again.
CREATE UNIQUE INDEX IF NOT EXISTS agent_purchases_once_idx ON agent_purchases (lineage_id, fingerprint)
    WHERE NOT again AND state IN ('awaiting_approval', 'approved', 'reserved', 'signed', 'unknown', 'paid');
CREATE UNIQUE INDEX IF NOT EXISTS agent_purchases_nonce_idx ON agent_purchases (connection_id, nonce) WHERE nonce IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_purchases_org_idx ON agent_purchases (org_id, created_at DESC, id);
CREATE INDEX IF NOT EXISTS agent_purchases_account_idx ON agent_purchases (account_id, created_at DESC);
CREATE INDEX IF NOT EXISTS agent_purchases_run_idx ON agent_purchases (run_id, created_at);
CREATE INDEX IF NOT EXISTS agent_purchases_due_idx ON agent_purchases (expires_at)
    WHERE state IN ('awaiting_approval', 'approved', 'reserved', 'signed');
CREATE INDEX IF NOT EXISTS agent_purchases_unknown_idx ON agent_purchases (checked_at NULLS FIRST) WHERE state = 'unknown';

