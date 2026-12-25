-- filename: 20261225232100200_agent_run_memory_jobs.sql
-- migration-compat: expand

-- +goose Up
-- Apart from the memories themselves, so one transaction locks few tables.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS agent_run_memory_jobs (
    run_id        uuid PRIMARY KEY REFERENCES agent_runs (id) ON DELETE CASCADE,
    account_id    uuid NOT NULL,
    attempts      integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    claimed_until timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_run_memory_jobs_created_idx ON agent_run_memory_jobs (created_at);
COMMENT ON TABLE agent_run_memory_jobs IS
    'ADR-20261224201500: succeeded runs whose content outboundd has yet to read for facts. Written with the run''s end; deleted once read.';

-- +goose Down
DROP TABLE IF EXISTS agent_run_memory_jobs;
