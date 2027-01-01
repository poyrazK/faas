-- filename: 20270101120000200_agent_purchase_approvals_validate.sql
-- migration-compat: expand
-- Validates the CHECKs 20270101120000100 widened, in a later transaction, so
-- the scans do not hold the ADDs' locks, and drops the narrower one.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_run_approvals VALIDATE CONSTRAINT agent_run_approvals_reason_v3_check;
ALTER TABLE agent_run_approvals DROP CONSTRAINT IF EXISTS agent_run_approvals_reason_v2_check;
ALTER TABLE app_webhooks VALIDATE CONSTRAINT app_webhooks_scope_chk;

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_approvals'::regclass
                    AND conname = 'agent_run_approvals_reason_v2_check') THEN
    ALTER TABLE agent_run_approvals ADD CONSTRAINT agent_run_approvals_reason_v2_check
      CHECK (reason IN ('policy', 'taint', 'rule', 'limit')) NOT VALID;
  END IF;
END
$$;
-- +goose StatementEnd
