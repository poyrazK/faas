-- filename: 20270101073631710_agent_trace_insight.sql
-- migration-compat: expand
-- ADR-20261228150000 amendment 1: traces of outside agents get an estimated
-- cost, loop marks, scores and a model's grades, as hosted runs have.

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Costs are in millionths of a millicent, so small calls add up exactly.
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS cost_micros bigint NOT NULL DEFAULT 0;
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS unpriced_calls integer NOT NULL DEFAULT 0;
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS unsettled_since timestamptz;
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS loop_tool text;
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS loop_repeats integer;
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS loop_calls integer;
-- When alerts count a trace: its last steps, its first failure and its loop
-- can all come long after it began.
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS updated_at timestamptz;
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS failed_at timestamptz;
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS loop_at timestamptz;
ALTER TABLE agent_trace_spans ADD COLUMN IF NOT EXISTS cost_micros bigint;
COMMENT ON COLUMN agent_traces.cost_micros IS
    'ADR-20261228150000 amendment 1: list-price estimate of the model calls, in millionths of a millicent. Never billed.';
COMMENT ON COLUMN agent_traces.unsettled_since IS
    'ADR-20261228150000 amendment 1: when the last steps arrived; null once the trace was looked at for loops and queued for grading.';
COMMENT ON COLUMN agent_trace_spans.cost_micros IS 'Null: not a model call, or its model or tokens are unknown.';
CREATE INDEX IF NOT EXISTS agent_traces_unsettled_idx ON agent_traces (unsettled_since) WHERE unsettled_since IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_traces_updated_idx ON agent_traces (account_id, updated_at);
CREATE INDEX IF NOT EXISTS agent_traces_failed_idx ON agent_traces (account_id, failed_at) WHERE failed_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_traces_loop_idx ON agent_traces (account_id, loop_at) WHERE loop_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS agent_trace_scores (
    account_id uuid NOT NULL,
    trace_id   uuid NOT NULL,
    name       text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9_-]{0,63}$'),
    source     text NOT NULL CHECK (source IN ('api', 'auto')),
    rater      text NOT NULL DEFAULT '' CHECK (char_length(rater) <= 128),
    value      double precision NOT NULL CHECK (value >= 0 AND value <= 1),
    comment    text NOT NULL DEFAULT '' CHECK (octet_length(comment) <= 4096),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, trace_id, name, source, rater),
    FOREIGN KEY (account_id, trace_id) REFERENCES agent_traces (account_id, trace_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_trace_scores_updated_idx ON agent_trace_scores (account_id, updated_at);
COMMENT ON TABLE agent_trace_scores IS
    'ADR-20261228150000 amendment 1: scores of an outside trace from 0 to 1. They go with their trace.';

-- An outside agent has no version, so its scoring belongs to its name.
CREATE TABLE IF NOT EXISTS agent_trace_scoring (
    account_id     uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    agent          text NOT NULL CHECK (octet_length(agent) BETWEEN 1 AND 256),
    integration_id uuid NOT NULL,
    scoring        jsonb NOT NULL,
    updated_at     timestamptz NOT NULL DEFAULT now(),
    -- The grades since this time answer the model and criteria of today.
    rubric_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, agent)
);
COMMENT ON TABLE agent_trace_scoring IS
    'ADR-20261228150000 amendment 1: the integration, model, criteria, sample and monthly budget that grade an outside agent''s traces.';

CREATE TABLE IF NOT EXISTS agent_trace_gradings (
    account_id      uuid NOT NULL,
    trace_id        uuid NOT NULL,
    agent           text NOT NULL CHECK (octet_length(agent) BETWEEN 1 AND 256),
    state           text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'done', 'skipped', 'failed')),
    reason          text CHECK (reason IS NULL OR char_length(reason) BETWEEN 1 AND 64),
    attempts        integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    claimed_until   timestamptz,
    claimed_at      timestamptz,
    next_attempt_at timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    finished_at     timestamptz,
    PRIMARY KEY (account_id, trace_id),
    FOREIGN KEY (account_id, trace_id) REFERENCES agent_traces (account_id, trace_id) ON DELETE CASCADE,
    CONSTRAINT agent_trace_gradings_finished_check CHECK ((finished_at IS NULL) = (state = 'pending')),
    CONSTRAINT agent_trace_gradings_why_check CHECK ((reason IS NOT NULL) = (state IN ('skipped', 'failed')))
);
CREATE INDEX IF NOT EXISTS agent_trace_gradings_pending_idx ON agent_trace_gradings (created_at) WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS agent_trace_gradings_agent_idx ON agent_trace_gradings (account_id, agent, created_at DESC);
CREATE INDEX IF NOT EXISTS agent_trace_gradings_turn_idx ON agent_trace_gradings (account_id, claimed_at DESC) WHERE claimed_at IS NOT NULL;
COMMENT ON TABLE agent_trace_gradings IS
    'ADR-20261228150000 amendment 1: outside traces a model grades. The grades are agent_trace_scores rows with source auto.';

-- It outlives the traces and the settings, so deleting either frees no part
-- of a limit.
CREATE TABLE IF NOT EXISTS agent_trace_scoring_days (
    account_id       uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    agent            text NOT NULL,
    day              date NOT NULL,
    graded           integer NOT NULL DEFAULT 0 CHECK (graded >= 0),
    spent_millicents bigint NOT NULL DEFAULT 0 CHECK (spent_millicents >= 0),
    PRIMARY KEY (account_id, agent, day)
);
COMMENT ON TABLE agent_trace_scoring_days IS
    'ADR-20261228150000 amendment 1: outside traces graded and the model spend of it, per agent and UTC day.';

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_trace_scores, agent_trace_scoring, agent_trace_gradings, agent_trace_scoring_days TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_trace_scoring_days;
DROP TABLE IF EXISTS agent_trace_gradings;
DROP TABLE IF EXISTS agent_trace_scoring;
DROP TABLE IF EXISTS agent_trace_scores;
ALTER TABLE agent_trace_spans DROP COLUMN IF EXISTS cost_micros;
ALTER TABLE agent_traces DROP COLUMN IF EXISTS loop_at, DROP COLUMN IF EXISTS failed_at, DROP COLUMN IF EXISTS updated_at, DROP COLUMN IF EXISTS loop_calls, DROP COLUMN IF EXISTS loop_repeats, DROP COLUMN IF EXISTS loop_tool,
    DROP COLUMN IF EXISTS unsettled_since, DROP COLUMN IF EXISTS unpriced_calls, DROP COLUMN IF EXISTS cost_micros;
