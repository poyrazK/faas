-- filename: 20261231202840200_agent_run_saved_checkouts_validate.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261224211500: checks the rows from before the constraints. VALIDATE
-- lets reads and writes go on.
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_run_checkpoints VALIDATE CONSTRAINT agent_run_checkpoints_checkout_check;
ALTER TABLE agent_run_workspaces VALIDATE CONSTRAINT agent_run_workspaces_checkout_check;
ALTER TABLE agent_run_workspaces VALIDATE CONSTRAINT agent_run_workspaces_image_check;

-- +goose Down
SELECT 1;
