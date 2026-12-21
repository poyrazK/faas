-- filename: 20261222120000100_agent_mission_parked_calls.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 1d (D2): a mission member's tool call refused
-- because the mission's budget is used up waits here, unanswered, until a
-- person raises the budget (park_budget_cents is the budget it waited on)
-- or the mission ends. The callback worker then runs it again through the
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
    parked_at timestamptz NOT NULL,
    lease_until timestamptz,
    lease_token uuid,
    CHECK ((lease_until IS NULL) = (lease_token IS NULL)),
    UNIQUE (endpoint_id, thread_id, call_id)
);
CREATE INDEX IF NOT EXISTS agent_mission_parked_calls_mission_idx ON agent_mission_parked_calls (mission_id, parked_at);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_mission_parked_calls;
