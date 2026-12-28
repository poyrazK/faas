-- filename: 20261228052600100_agent_long_runs.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261227160000 §1: agent runs of up to 8 hours. The next migration
-- validates the wider checks and drops the old ones, which hold until then.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
DO $do$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid = 'agent_versions'::regclass AND conname = 'agent_versions_timeout_sec_range') THEN
        ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_timeout_sec_range
            CHECK (timeout_sec BETWEEN 1 AND 28800) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid = 'agent_runs'::regclass AND conname = 'agent_runs_timeout_sec_range') THEN
        ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_timeout_sec_range
            CHECK (timeout_sec BETWEEN 1 AND 28800) NOT VALID;
    END IF;
END;
$do$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_versions DROP CONSTRAINT IF EXISTS agent_versions_timeout_sec_range;
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_timeout_sec_range;
