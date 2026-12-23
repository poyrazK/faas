-- filename: 20261223111034230_agent_mission_parked_calls.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 1d (D2): a mission member's tool call refused
-- because the mission's budget is used up waits here, unanswered, until a
-- person raises the budget (park_budget_cents is the budget it waited on),
-- the budget has room again or the mission ends. The callback worker then runs it again through the
-- ordinary tool path, which answers it. invocation is the sealed RAP
-- invocation; it carries the thread's callback URL.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_mission_parked_calls (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    call_id text NOT NULL CHECK (char_length(call_id) BETWEEN 1 AND 512),
    operation text NOT NULL CHECK (char_length(operation) BETWEEN 1 AND 64),
    invocation bytea NOT NULL CHECK (octet_length(invocation) BETWEEN 1 AND 1048576),
    park_budget_cents bigint NOT NULL CHECK (park_budget_cents >= 1),
    -- The mission had reached its budget, rather than one price not fitting:
    -- the call runs again once the budget has room.
    budget_full boolean NOT NULL DEFAULT false,
    parked_at timestamptz NOT NULL,
    lease_until timestamptz,
    lease_token uuid,
    -- Resume attempts since it parked; a call that keeps failing is answered.
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    CHECK ((lease_until IS NULL) = (lease_token IS NULL)),
    UNIQUE (endpoint_id, thread_id, call_id)
);
CREATE INDEX IF NOT EXISTS agent_mission_parked_calls_mission_idx ON agent_mission_parked_calls (mission_id, parked_at);
-- Slice 1d: one notice per mission and budget once that budget is reached
-- or a call waits on it. apid writes it; meterd emails the people who may
-- decide and posts to the agent approval channels.
CREATE TABLE IF NOT EXISTS agent_mission_budget_notices (
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    budget_cents bigint NOT NULL CHECK (budget_cents >= 1),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    org_id uuid,
    title text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 200),
    review_url text NOT NULL CHECK (char_length(review_url) BETWEEN 1 AND 2048),
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'sent', 'skipped', 'failed')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 10),
    available_at timestamptz NOT NULL,
    lease_until timestamptz,
    channels_notified_at timestamptz,
    last_error text CHECK (last_error IS NULL OR char_length(last_error) <= 256),
    created_at timestamptz NOT NULL,
    finished_at timestamptz,
    PRIMARY KEY (mission_id, budget_cents),
    CHECK ((state = 'pending') = (finished_at IS NULL))
);
CREATE INDEX IF NOT EXISTS agent_mission_budget_notices_due_idx ON agent_mission_budget_notices (available_at) WHERE state = 'pending';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_mission_budget_notices;
DROP TABLE IF EXISTS agent_mission_parked_calls;
