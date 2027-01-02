-- filename: 20270102102524100_agent_run_model_error.sql
-- migration-compat: expand
-- ADR-20261224190100 amendment 1: why a run's latest model call failed, when
-- neither its spend cap nor a mission refused it. The columns are nullable and
-- rewrite nothing; their CHECK is added NOT VALID and then validated in its own
-- transaction.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
ALTER TABLE agent_run_ai_spend ADD COLUMN IF NOT EXISTS model_error_outcome text, ADD COLUMN IF NOT EXISTS model_error_message text;
COMMENT ON COLUMN agent_run_ai_spend.model_error_outcome IS
    'ADR-20261224190100: the outcome code of a run that fails after this model call, its latest. NULL when that call was answered.';
COMMENT ON COLUMN agent_run_ai_spend.model_error_message IS
    'ADR-20261224190100: why the call failed, in the gateway''s words; never a provider''s text.';
-- +goose StatementBegin
DO $do$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_ai_spend'::regclass AND conname = 'agent_run_ai_spend_model_error_check') THEN
    ALTER TABLE agent_run_ai_spend ADD CONSTRAINT agent_run_ai_spend_model_error_check CHECK (
      (model_error_outcome IS NULL) = (model_error_message IS NULL)
      AND (model_error_outcome IS NULL OR model_error_outcome IN ('model_refused', 'model_call_failed'))
      AND (model_error_message IS NULL OR octet_length(model_error_message) <= 1024)) NOT VALID;
  END IF;
END
$do$;
-- +goose StatementEnd
ALTER TABLE agent_run_ai_spend VALIDATE CONSTRAINT agent_run_ai_spend_model_error_check;

-- +goose Down
-- Forward-only: keep recorded failures.
SELECT 1;
