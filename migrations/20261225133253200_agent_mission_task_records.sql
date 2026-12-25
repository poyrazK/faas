-- filename: 20261225133253200_agent_mission_task_records.sql
-- migration-compat: expand
-- ADR-20261225073835 slice 1: a mission's tasks, their claims and their
-- threads. A claim row keeps who held the task and the cost it reported.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_mission_tasks (
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    number integer NOT NULL CHECK (number BETWEEN 1 AND 4096),
    title text NOT NULL CHECK (octet_length(title) BETWEEN 1 AND 200),
    brief text NOT NULL DEFAULT '' CHECK (octet_length(brief) <= 16384),
    labels text[] NOT NULL DEFAULT '{}' CHECK (cardinality(labels) <= 8),
    needs integer[] NOT NULL DEFAULT '{}' CHECK (cardinality(needs) <= 16),
    assignee_id uuid,
    result_schema jsonb CHECK (octet_length(result_schema::text) <= 65536),
    state text NOT NULL CHECK (state IN ('waiting', 'ready', 'claimed', 'blocked', 'done', 'failed', 'cancelled')),
    created_by uuid NOT NULL,
    created_by_name text NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 5),
    claim_number integer NOT NULL DEFAULT 0 CHECK (claim_number >= 0),
    claimed_by uuid,
    claim_hash bytea CHECK (octet_length(claim_hash) = 32),
    lease_until timestamptz,
    result jsonb CHECK (octet_length(result::text) <= 65536),
    finished_at timestamptz,
    PRIMARY KEY (mission_id, number),
    CHECK ((state = 'claimed') = (claimed_by IS NOT NULL AND claim_hash IS NOT NULL AND lease_until IS NOT NULL)),
    CHECK ((state IN ('done', 'failed', 'cancelled')) = (finished_at IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS agent_mission_tasks_lease_idx ON agent_mission_tasks (lease_until) WHERE state = 'claimed';

CREATE TABLE IF NOT EXISTS agent_mission_task_claims (
    mission_id uuid NOT NULL,
    number integer NOT NULL,
    claim_number integer NOT NULL,
    participant_id uuid NOT NULL,
    participant text NOT NULL,
    claimed_at timestamptz NOT NULL,
    ended_at timestamptz,
    outcome text NOT NULL DEFAULT '' CHECK (outcome IN ('', 'done', 'failed', 'blocked', 'released', 'expired', 'cancelled', 'removed')),
    -- What the agent says the claim has cost so far; NULL until it reports.
    reported_millicents bigint CHECK (reported_millicents >= 0),
    -- Slice 3: the hosted run a worker started for the claim, the model
    -- spend it was left, and whether it may still be running.
    run_id uuid,
    run_budget_millicents bigint CHECK (run_budget_millicents >= 1),
    run_open boolean NOT NULL DEFAULT false,
    PRIMARY KEY (mission_id, number, claim_number),
    FOREIGN KEY (mission_id, number) REFERENCES agent_mission_tasks (mission_id, number) ON DELETE CASCADE,
    CHECK ((outcome = '') = (ended_at IS NULL)),
    CHECK ((run_id IS NULL) = (run_budget_millicents IS NULL) AND (run_id IS NOT NULL OR NOT run_open))
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_mission_task_claims_run_idx ON agent_mission_task_claims (run_id) WHERE run_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_mission_task_claims_open_run_idx ON agent_mission_task_claims (claimed_at) WHERE run_open;

CREATE TABLE IF NOT EXISTS agent_mission_task_messages (
    mission_id uuid NOT NULL,
    seq bigint NOT NULL CHECK (seq >= 1),
    number integer NOT NULL,
    kind text NOT NULL CHECK (kind IN ('comment', 'progress', 'question', 'answer', 'result', 'state')),
    -- The state this message put the task in, or '' when it did not change it.
    state text NOT NULL DEFAULT '' CHECK (state IN ('', 'waiting', 'ready', 'claimed', 'blocked', 'done', 'failed', 'cancelled')),
    author_id uuid,
    author text NOT NULL,
    author_kind text NOT NULL CHECK (author_kind IN ('person', 'profile', 'key', 'app', 'agent', 'platform')),
    body text NOT NULL DEFAULT '' CHECK (char_length(body) <= 10000),
    created_at timestamptz NOT NULL,
    redacted_at timestamptz,
    redacted_by text NOT NULL DEFAULT '',
    PRIMARY KEY (mission_id, seq),
    FOREIGN KEY (mission_id, number) REFERENCES agent_mission_tasks (mission_id, number) ON DELETE CASCADE,
    CHECK (kind <> 'state' OR state <> ''),
    CHECK (redacted_at IS NULL OR body = '')
);
CREATE INDEX IF NOT EXISTS agent_mission_task_messages_task_idx ON agent_mission_task_messages (mission_id, number, seq);
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_mission_task_messages;
DROP TABLE IF EXISTS agent_mission_task_claims;
DROP TABLE IF EXISTS agent_mission_tasks;
-- +goose StatementEnd
