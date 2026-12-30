-- filename: 20261228052600200_agent_long_runs_validate.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261227160000 §1. VALIDATE lets reads and writes go on, and the wider
-- checks accept every row the dropped ones did.
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_versions VALIDATE CONSTRAINT agent_versions_timeout_sec_range;
ALTER TABLE agent_runs VALIDATE CONSTRAINT agent_runs_timeout_sec_range;
ALTER TABLE agent_versions DROP CONSTRAINT IF EXISTS agent_versions_timeout_sec_check;
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_timeout_sec_check;

-- +goose Down
-- Rows over an hour may exist, so the old limit holds for new ones only.
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_timeout_sec_check
    CHECK (timeout_sec BETWEEN 1 AND 3600) NOT VALID;
ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_timeout_sec_check
    CHECK (timeout_sec BETWEEN 1 AND 3600) NOT VALID;
