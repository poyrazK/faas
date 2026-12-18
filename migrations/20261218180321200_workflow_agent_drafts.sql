-- filename: 20261218180321200_workflow_agent_drafts.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- One bounded preview per model step. Only the latest invocation's text
-- survives retries. The regular journal is the source of completed results.
CREATE TABLE IF NOT EXISTS workflow_agent_drafts (
    run_id uuid NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
    session_id uuid NOT NULL REFERENCES workflow_agent_sessions(id) ON DELETE CASCADE,
    seq integer NOT NULL CHECK (seq BETWEEN 1 AND 999),
    invocation integer NOT NULL CHECK (invocation > 0),
    turn integer NOT NULL CHECK (turn BETWEEN 1 AND 9999),
    first_slot integer NOT NULL DEFAULT 0 CHECK (first_slot BETWEEN 0 AND 2047),
    chunks text[] NOT NULL DEFAULT '{}',
    PRIMARY KEY (run_id, seq),
    CHECK (first_slot + cardinality(chunks) < 2048),
    CHECK (octet_length(array_to_string(chunks, '')) <= 16384)
);
CREATE INDEX IF NOT EXISTS workflow_agent_drafts_session ON workflow_agent_drafts (session_id);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS workflow_agent_drafts;
