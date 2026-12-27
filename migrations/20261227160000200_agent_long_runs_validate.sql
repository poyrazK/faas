-- filename: 20261227160000200_agent_long_runs_validate.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261227160000 §1. VALIDATE lets reads and writes go on.
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_versions VALIDATE CONSTRAINT agent_versions_timeout_sec_check;
ALTER TABLE agent_runs VALIDATE CONSTRAINT agent_runs_timeout_sec_check;

-- +goose Down
SELECT 1;
