-- filename: 20270101131500100_agent_scripts.sql
-- migration-compat: expand
-- ADR-20270101112736 slice 1: scripts of an agent, and the runs that follow one.

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS agent_scripts (
    agent_id   uuid NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    account_id uuid NOT NULL,
    -- Goes up by one each time the source changes.
    revision   integer NOT NULL DEFAULT 1 CHECK (revision > 0),
    source     text NOT NULL CHECK (octet_length(source) BETWEEN 1 AND 65536),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (agent_id, name)
);
CREATE INDEX IF NOT EXISTS agent_scripts_account_idx ON agent_scripts (account_id);
COMMENT ON TABLE agent_scripts IS
    'ADR-20270101112736: Python scripts that repeat an agent''s task without its model.';

-- The script a run follows, as it was when the run was admitted.
CREATE TABLE IF NOT EXISTS agent_run_scripts (
    run_id          uuid PRIMARY KEY REFERENCES agent_runs (id) ON DELETE CASCADE,
    account_id      uuid NOT NULL,
    name            text NOT NULL,
    revision        integer NOT NULL CHECK (revision > 0),
    source          text NOT NULL,
    stopped_at_step text CHECK (char_length(stopped_at_step) <= 80)
);
COMMENT ON TABLE agent_run_scripts IS
    'ADR-20270101112736: the script a run follows in place of its agent''s harness, copied at admission.';

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_scripts, agent_run_scripts TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_run_scripts;
DROP TABLE IF EXISTS agent_scripts;
