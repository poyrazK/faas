-- filename: 20261227160000100_agent_long_runs.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261227160000 §1: agent runs of up to 8 hours. The wider checks accept
-- every row the old ones did, and the next migration validates them.
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_versions DROP CONSTRAINT IF EXISTS agent_versions_timeout_sec_check;
ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_timeout_sec_check
    CHECK (timeout_sec BETWEEN 1 AND 28800) NOT VALID;
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_timeout_sec_check;
ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_timeout_sec_check
    CHECK (timeout_sec BETWEEN 1 AND 28800) NOT VALID;

-- +goose Down
-- Rows over an hour may exist, so the old limit holds for new ones only.
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_versions DROP CONSTRAINT IF EXISTS agent_versions_timeout_sec_check;
ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_timeout_sec_check
    CHECK (timeout_sec BETWEEN 1 AND 3600) NOT VALID;
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_timeout_sec_check;
ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_timeout_sec_check
    CHECK (timeout_sec BETWEEN 1 AND 3600) NOT VALID;
