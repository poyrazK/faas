-- filename: 20261227213909714_agent_run_mission_refusal.sql
-- migration-compat: expand
-- ADR-20261225073835 amendment 4: why the gateway refused a run's latest
-- model call, when a mission and not the run's own cap refused it. The column
-- is nullable and rewrites nothing; its CHECK is added NOT VALID and then
-- validated in its own transaction.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
ALTER TABLE agent_run_ai_spend ADD COLUMN IF NOT EXISTS mission_refusal text;
COMMENT ON COLUMN agent_run_ai_spend.mission_refusal IS
    'ADR-20261225073835: the mission stop that refused the run''s latest model call; tagged_ when only the call''s tag named the mission. NULL when the run''s own cap refused it.';
-- +goose StatementBegin
DO $do$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_ai_spend'::regclass AND conname = 'agent_run_ai_spend_mission_refusal_check') THEN
    ALTER TABLE agent_run_ai_spend ADD CONSTRAINT agent_run_ai_spend_mission_refusal_check CHECK (
      mission_refusal IS NULL OR (refused_at IS NOT NULL AND mission_refusal IN (
        'mission_budget_reached', 'mission_closed', 'tagged_mission_budget_reached', 'tagged_mission_closed'))) NOT VALID;
  END IF;
END
$do$;
-- +goose StatementEnd
ALTER TABLE agent_run_ai_spend VALIDATE CONSTRAINT agent_run_ai_spend_mission_refusal_check;

-- +goose Down
-- Forward-only: keep recorded refusals.
SELECT 1;
