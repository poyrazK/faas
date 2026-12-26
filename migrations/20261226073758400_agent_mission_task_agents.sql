-- filename: 20261226073758400_agent_mission_task_agents.sql
-- migration-compat: expand
-- ADR-20261225073835 slices 2 and 3: a hosted thread is woken when a task
-- it follows changes, and a hosted run agent takes tasks as a worker.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_mission_task_subscriptions (
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    app_id uuid NOT NULL,
    account_id uuid NOT NULL,
    issuer_org text NOT NULL DEFAULT '',
    issuer_account text NOT NULL DEFAULT '',
    issuer_revision bigint NOT NULL DEFAULT 0,
    issued_at timestamptz NOT NULL,
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) <= 512),
    states text[] NOT NULL CHECK (cardinality(states) BETWEEN 1 AND 5 AND states <@ ARRAY['ready', 'blocked', 'done', 'failed', 'cancelled']),
    labels text[] NOT NULL DEFAULT '{}' CHECK (cardinality(labels) <= 8),
    notified_seq bigint NOT NULL DEFAULT 0 CHECK (notified_seq >= 0),
    -- The latest message that changed a followed task, and what it changed.
    due_seq bigint NOT NULL DEFAULT 0 CHECK (due_seq >= 0),
    due_task integer NOT NULL DEFAULT 0 CHECK (due_task >= 0),
    due_state text NOT NULL DEFAULT '' CHECK (due_state IN ('', 'ready', 'blocked', 'done', 'failed', 'cancelled')),
    next_attempt_at timestamptz,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (mission_id, endpoint_id, thread_id)
);
CREATE INDEX IF NOT EXISTS agent_mission_task_subscriptions_due_idx ON agent_mission_task_subscriptions (next_attempt_at) WHERE next_attempt_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS agent_mission_workers (
    participant_id uuid PRIMARY KEY REFERENCES agent_mission_participants(id) ON DELETE CASCADE,
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    -- The account whose agent runs and which pays for it.
    account_id uuid NOT NULL,
    agent text NOT NULL CHECK (char_length(agent) BETWEEN 1 AND 100),
    labels text[] NOT NULL DEFAULT '{}' CHECK (cardinality(labels) <= 8),
    max_runs integer NOT NULL CHECK (max_runs BETWEEN 1 AND 16),
    next_attempt_at timestamptz NOT NULL,
    -- Why it takes no more tasks until someone adds it again, or ''.
    stopped_reason text NOT NULL DEFAULT '' CHECK (char_length(stopped_reason) <= 500),
    created_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS agent_mission_workers_due_idx ON agent_mission_workers (next_attempt_at) WHERE stopped_reason = '';
CREATE INDEX IF NOT EXISTS agent_mission_workers_mission_idx ON agent_mission_workers (mission_id);
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_mission_workers;
DROP TABLE IF EXISTS agent_mission_task_subscriptions;
-- +goose StatementEnd
