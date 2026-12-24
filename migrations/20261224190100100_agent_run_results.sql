-- filename: 20261224190100100_agent_run_results.sql
-- migration-compat: expand
-- ADR-20261224190100: checked results, GitHub results and budget stops. The
-- columns are nullable and rewrite nothing. Each CHECK is added NOT VALID and
-- then validated, in its own transaction, and the wider destination CHECK is
-- in force before the one it replaces is dropped.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
-- A version may require its runs' result.json to match a JSON Schema.
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS result_schema jsonb;
-- One run may ask for its own model spend cap in place of its version's.
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS requested_ai_budget_millicents bigint;
-- Set when outboundd refuses a call for the cap, and cleared when a later
-- call fits after all.
ALTER TABLE agent_run_ai_spend ADD COLUMN IF NOT EXISTS refused_at timestamptz;
COMMENT ON COLUMN agent_run_ai_spend.refused_at IS
    'ADR-20261224190100: the run''s latest model call was refused by its spend cap.';
-- +goose StatementBegin
DO $do$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_versions'::regclass AND conname = 'agent_versions_result_schema_check') THEN
    ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_result_schema_check CHECK (result_schema IS NULL OR jsonb_typeof(result_schema) = 'object') NOT VALID;
  END IF;
END
$do$;
-- +goose StatementEnd
ALTER TABLE agent_versions VALIDATE CONSTRAINT agent_versions_result_schema_check;
-- +goose StatementBegin
DO $do$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_runs'::regclass AND conname = 'agent_runs_requested_ai_budget_check') THEN
    ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_requested_ai_budget_check CHECK (requested_ai_budget_millicents IS NULL OR requested_ai_budget_millicents > 0) NOT VALID;
  END IF;
END
$do$;
-- +goose StatementEnd
ALTER TABLE agent_runs VALIDATE CONSTRAINT agent_runs_requested_ai_budget_check;
-- +goose StatementBegin
DO $do$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_deliveries'::regclass AND conname = 'agent_deliveries_destination_v2_check') THEN
    ALTER TABLE agent_deliveries ADD CONSTRAINT agent_deliveries_destination_v2_check CHECK (
      destination IN ('github_comment', 'bucket', 'email', 'github_review', 'github_check', 'github_pull_request')) NOT VALID;
  END IF;
END
$do$;
-- +goose StatementEnd
ALTER TABLE agent_deliveries VALIDATE CONSTRAINT agent_deliveries_destination_v2_check;
-- +goose StatementBegin
DO $do$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_deliveries'::regclass AND conname = 'agent_deliveries_github_result_check') THEN
    ALTER TABLE agent_deliveries ADD CONSTRAINT agent_deliveries_github_result_check CHECK (
      (destination NOT IN ('github_review', 'github_check')
        OR (installation_id IS NOT NULL AND repository IS NOT NULL AND number IS NOT NULL))
      AND (destination <> 'github_pull_request' OR (installation_id IS NOT NULL AND repository IS NOT NULL))) NOT VALID;
  END IF;
END
$do$;
-- +goose StatementEnd
ALTER TABLE agent_deliveries VALIDATE CONSTRAINT agent_deliveries_github_result_check;
ALTER TABLE agent_deliveries DROP CONSTRAINT IF EXISTS agent_deliveries_destination_check;

-- +goose Down
-- Forward-only: keep recorded results.
SELECT 1;
