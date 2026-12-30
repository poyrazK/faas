-- filename: 20261229101647200_agent_tool_rules_validate.sql
-- migration-compat: expand
-- ADR-20261228090000: validates the CHECK 20261229101647100 added, in its own
-- transaction so the scan never blocks writes, before briefly locking to drop
-- the narrower one.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE agent_run_approvals VALIDATE CONSTRAINT agent_run_approvals_reason_v2_check;

ALTER TABLE agent_run_approvals DROP CONSTRAINT IF EXISTS agent_run_approvals_reason_check;

-- +goose Down
SET lock_timeout = '5s';
-- Rows with the new reasons may exist until 20261229101647100 rolls back, so
-- the narrower CHECK comes back NOT VALID.
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_approvals'::regclass AND conname = 'agent_run_approvals_reason_check') THEN
    ALTER TABLE agent_run_approvals ADD CONSTRAINT agent_run_approvals_reason_check CHECK (reason IN ('policy', 'taint')) NOT VALID;
  END IF;
END
$$;
-- +goose StatementEnd
