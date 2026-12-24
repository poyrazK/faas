-- filename: 20261224211000200_agent_run_checkpoints_validate.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261224190000: checks the rows from before the constraints. VALIDATE
-- lets reads and writes go on.
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_run_continuations VALIDATE CONSTRAINT agent_run_continuations_from_step_check;
ALTER TABLE agent_run_workspaces VALIDATE CONSTRAINT agent_run_workspaces_checkpoints_stopped_check;

-- +goose Down
SELECT 1;
