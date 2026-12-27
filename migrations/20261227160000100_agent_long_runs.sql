-- filename: 20261227160000100_agent_long_runs.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261227160000 §1: agent runs of up to 8 hours. The next migration
-- validates the wider checks and drops the old ones, which hold until then.
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_timeout_sec_range
    CHECK (timeout_sec BETWEEN 1 AND 28800) NOT VALID;
ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_timeout_sec_range
    CHECK (timeout_sec BETWEEN 1 AND 28800) NOT VALID;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_versions DROP CONSTRAINT IF EXISTS agent_versions_timeout_sec_range;
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_timeout_sec_range;
