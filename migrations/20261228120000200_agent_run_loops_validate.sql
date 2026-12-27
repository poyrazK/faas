-- filename: 20261228120000200_agent_run_loops_validate.sql
-- migration-compat: expand
-- Validates the CHECKs 20261228120000100 added, in a later transaction, so
-- the scans do not hold the ADD's lock.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_run_events VALIDATE CONSTRAINT agent_run_events_type_check;
ALTER TABLE agent_versions VALIDATE CONSTRAINT agent_versions_loop_limit_check;

-- +goose Down
-- Validation leaves nothing to undo.
SELECT 1;
