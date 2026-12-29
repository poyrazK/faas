-- filename: 20261229130249400_agent_run_callers.sql
-- migration-compat: expand
-- ADR-20261222121500 amendment 6: the trace of the request that started a run
-- through the API, so that `gregale trace` goes from that request to the run.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_run_callers (
    run_id     uuid PRIMARY KEY REFERENCES agent_runs (id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    trace_id   text NOT NULL CHECK (trace_id ~ '^[0-9a-f]{32}$'),
    span_id    text NOT NULL CHECK (span_id ~ '^[0-9a-f]{16}$')
);
CREATE INDEX IF NOT EXISTS agent_run_callers_trace_idx ON agent_run_callers (account_id, trace_id);
COMMENT ON TABLE agent_run_callers IS
    'ADR-20261222121500 amendment 6: the W3C trace context a run was started with. IDs only.';

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_run_callers TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_run_callers;
