-- filename: 20261229130249100_agent_run_loops.sql
-- migration-compat: expand
-- ADR-20261222121500 amendment 5: a run that keeps making the same tool calls
-- is marked, and its version may have it stopped. The loop_limit
-- CHECK is added NOT VALID; 20261229130249200 validates it and lets the
-- timeline hold loop_detected events.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS loop_limit integer;
COMMENT ON COLUMN agent_versions.loop_limit IS
    'ADR-20261222121500 amendment 5: repeats after which a looping run''s model calls are refused; null never stops one.';

-- One row per run and tool, at most: repeats is the longest loop seen.
CREATE TABLE IF NOT EXISTS agent_run_loops (
    run_id           uuid NOT NULL REFERENCES agent_runs (id) ON DELETE CASCADE,
    tool             text NOT NULL CHECK (char_length(tool) BETWEEN 1 AND 128),
    account_id       uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    repeats          integer NOT NULL CHECK (repeats > 0),
    calls            integer NOT NULL CHECK (calls > 0),
    first_at         timestamptz NOT NULL DEFAULT now(),
    last_at          timestamptz NOT NULL DEFAULT now(),
    stopped_at       timestamptz,
    PRIMARY KEY (run_id, tool)
);
CREATE INDEX IF NOT EXISTS agent_run_loops_account_idx ON agent_run_loops (account_id, first_at DESC);
COMMENT ON TABLE agent_run_loops IS
    'ADR-20261222121500 amendment 5: tool calls a run kept repeating with the same result, written by outboundd. Names and counts only.';

-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_versions'::regclass AND conname = 'agent_versions_loop_limit_check') THEN
  ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_loop_limit_check CHECK (loop_limit BETWEEN 5 AND 100) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_run_loops TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_run_loops;
ALTER TABLE agent_versions DROP COLUMN IF EXISTS loop_limit;
