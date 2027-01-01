-- filename: 20270101092000300_agent_version_egress_validate.sql
-- migration-compat: expand
-- ADR-20261226200000 §6. Lets secretd record the values it seals for an agent
-- run: the wider created_by CHECK is added NOT VALID under a new name and
-- validated before the old one goes. Also validates the CHECK
-- 20270101092000200 added. Every step commits on its own and is guarded, so a
-- rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE agent_versions VALIDATE CONSTRAINT agent_versions_egress_check;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_credential_seal_audit'::regclass AND conname = 'sandbox_credential_seal_audit_created_by_run_check') THEN
  ALTER TABLE sandbox_credential_seal_audit ADD CONSTRAINT sandbox_credential_seal_audit_created_by_run_check
   CHECK (created_by ~ '^(key|account|run):[0-9A-Za-z_-]{1,64}$') NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_credential_seal_audit VALIDATE CONSTRAINT sandbox_credential_seal_audit_created_by_run_check;
ALTER TABLE sandbox_credential_seal_audit DROP CONSTRAINT IF EXISTS sandbox_credential_seal_audit_created_by_check;
RESET lock_timeout;

-- +goose Down
-- The wider CHECK stays: rows that use it may exist.
SELECT 1;
