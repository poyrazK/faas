-- filename: 20261229160546200_agent_run_fanout_stopped_validate.sql
-- migration-compat: expand

-- +goose Up
-- Validates the CHECK of 20261229160546100 without blocking writes.
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_run_fanout_members VALIDATE CONSTRAINT agent_run_fanout_members_verdict_values_check;

-- +goose Down
SELECT 1;
