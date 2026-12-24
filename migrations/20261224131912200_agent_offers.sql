-- filename: 20261224131912200_agent_offers.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
-- Each foreign key locks the table it references, so every statement commits
-- on its own and never holds more than three at once.
SET lock_timeout = '5s';

-- ADR-20261222164500 slice 2: a seller offers an agent to its platform
-- tenants at a price per successful run. Every change is a new immutable
-- revision; a run records the revision it was admitted under.
CREATE TABLE IF NOT EXISTS agent_offers (
    agent_id        uuid PRIMARY KEY,
    account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    state           text NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'withdrawn')),
    latest_revision integer NOT NULL DEFAULT 1 CHECK (latest_revision >= 1),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_offers_agent_fkey FOREIGN KEY (account_id, agent_id) REFERENCES agents(account_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_offers_account_idx ON agent_offers (account_id);

CREATE TABLE IF NOT EXISTS agent_offer_revisions (
    agent_id         uuid NOT NULL REFERENCES agent_offers(agent_id) ON DELETE CASCADE,
    revision         integer NOT NULL CHECK (revision >= 1),
    title            text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 120),
    description      text NOT NULL DEFAULT '' CHECK (char_length(description) <= 2000),
    agent_version    integer,
    pricing_model    text NOT NULL CHECK (pricing_model IN ('per_run', 'usage')),
    price_millicents bigint NOT NULL CHECK (price_millicents BETWEEN 0 AND 1000000000),
    -- Usage pricing (slice 6): what is added to model cost, the seller's own
    -- price of a GB-hour of measured run memory, and whether a run that did
    -- not succeed is charged for what it used.
    ai_markup_basis_points integer NOT NULL DEFAULT 0 CHECK (ai_markup_basis_points BETWEEN 0 AND 100000),
    compute_millicents_per_gb_hour bigint NOT NULL DEFAULT 0 CHECK (compute_millicents_per_gb_hour BETWEEN 0 AND 10000000),
    charge_failed_runs boolean NOT NULL DEFAULT false,
    -- Whose provider key a tenant's run calls models with (slice 3).
    model_key        text NOT NULL DEFAULT 'seller' CHECK (model_key IN ('seller', 'customer')),
    -- What a customer may send when it starts a run itself (slice 4). json,
    -- not jsonb: the order of its properties is the order a form shows them.
    input_schema     json CHECK (json_typeof(input_schema) = 'object' AND octet_length(input_schema::text) <= 65536),
    customer_start   boolean NOT NULL DEFAULT false,
    created_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (agent_id, revision),
    CONSTRAINT agent_offer_revisions_pricing_check CHECK (CASE pricing_model WHEN 'usage' THEN price_millicents = 0
        ELSE ai_markup_basis_points = 0 AND compute_millicents_per_gb_hour = 0 AND NOT charge_failed_runs END),
    CONSTRAINT agent_offer_revisions_start_check CHECK (NOT customer_start OR input_schema IS NOT NULL),
    CONSTRAINT agent_offer_revisions_version_fkey FOREIGN KEY (agent_id, agent_version) REFERENCES agent_versions(agent_id, version) ON DELETE CASCADE
);

ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS offer_revision integer;

-- Runs admitted under an offer that have no charge yet. The admitting
-- transaction adds the row and the charging one removes it, so meterd never
-- searches finished runs.
CREATE TABLE IF NOT EXISTS agent_run_charge_queue (
    run_id         uuid PRIMARY KEY REFERENCES agent_runs(id) ON DELETE CASCADE,
    -- The most the run can charge, fixed when it is admitted.
    max_millicents bigint NOT NULL CHECK (max_millicents >= 0)
);

CREATE TABLE IF NOT EXISTS agent_run_charges (
    run_id            uuid PRIMARY KEY REFERENCES agent_runs(id) ON DELETE CASCADE,
    account_id        uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    tenant_id         uuid NOT NULL,
    agent_id          uuid NOT NULL,
    offer_revision    integer NOT NULL,
    pricing_model     text NOT NULL CHECK (pricing_model IN ('per_run', 'usage')),
    amount_millicents bigint NOT NULL CHECK (amount_millicents >= 0),
    -- What a usage-priced run used, and whether its maximum cut the amount.
    ai_cost_millicents bigint NOT NULL DEFAULT 0 CHECK (ai_cost_millicents >= 0),
    compute_mb_ms     bigint NOT NULL DEFAULT 0 CHECK (compute_mb_ms >= 0),
    capped            boolean NOT NULL DEFAULT false,
    reason            text NOT NULL CHECK (reason IN ('succeeded', 'included', 'not_succeeded', 'unsuccessful', 'platform_fault')),
    finished_at       timestamptz NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_run_charges_free_check CHECK (reason IN ('succeeded', 'unsuccessful') OR amount_millicents = 0),
    CONSTRAINT agent_run_charges_tenant_fkey FOREIGN KEY (account_id, tenant_id) REFERENCES platform_tenants(account_id, id) ON DELETE CASCADE,
    CONSTRAINT agent_run_charges_offer_fkey FOREIGN KEY (agent_id, offer_revision) REFERENCES agent_offer_revisions(agent_id, revision) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_run_charges_tenant_idx ON agent_run_charges (tenant_id, finished_at, run_id);

CREATE TABLE IF NOT EXISTS agent_run_charge_waivers (
    run_id          uuid PRIMARY KEY REFERENCES agent_run_charges(run_id) ON DELETE CASCADE,
    account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    reason          text NOT NULL CHECK (char_length(reason) BETWEEN 1 AND 500),
    credit_grant_id uuid REFERENCES platform_tenant_credit_grants(id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now()
);

-- The runs a statement revision bills. A draft lists them so that
-- finalizing checks exactly those runs; a superseded draft lists none.
CREATE TABLE IF NOT EXISTS platform_tenant_statement_agent_runs (
    statement_id uuid NOT NULL REFERENCES platform_tenant_statements(id) ON DELETE CASCADE,
    run_id       uuid NOT NULL REFERENCES agent_run_charges(run_id) ON DELETE CASCADE,
    PRIMARY KEY (statement_id, run_id)
);
CREATE INDEX IF NOT EXISTS platform_tenant_statement_agent_runs_run_idx ON platform_tenant_statement_agent_runs (run_id);

-- The agents a tenant plan lists, and the runs it includes.
CREATE TABLE IF NOT EXISTS platform_tenant_plan_agents (
    plan_id                 uuid NOT NULL REFERENCES platform_tenant_plans(id) ON DELETE CASCADE,
    agent_id                uuid NOT NULL,
    account_id              uuid NOT NULL,
    included_runs_per_month bigint NOT NULL DEFAULT 0 CHECK (included_runs_per_month BETWEEN 0 AND 1000000),
    -- How often a customer on the plan may start the agent itself (slice 4);
    -- null leaves the platform's ceilings.
    max_runs_per_day        integer CHECK (max_runs_per_day >= 0),
    max_concurrent          integer CHECK (max_concurrent >= 0),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (plan_id, agent_id),
    CONSTRAINT platform_tenant_plan_agents_agent_fkey FOREIGN KEY (account_id, agent_id) REFERENCES agents(account_id, id) ON DELETE CASCADE
);

RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP TABLE IF EXISTS platform_tenant_plan_agents;
DROP TABLE IF EXISTS platform_tenant_statement_agent_runs;
DROP TABLE IF EXISTS agent_run_charge_waivers;
DROP TABLE IF EXISTS agent_run_charges;
DROP TABLE IF EXISTS agent_run_charge_queue;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS offer_revision;
DROP TABLE IF EXISTS agent_offer_revisions;
DROP TABLE IF EXISTS agent_offers;
RESET lock_timeout;
