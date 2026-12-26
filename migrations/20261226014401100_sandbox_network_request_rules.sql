-- filename: 20261226014401100_sandbox_network_request_rules.sql
-- migration-compat: expand
-- ADR-20261226014200: a session's request rules as GET shows them. apid is the
-- only writer; what enforces them is the copy sealed in credentials_sealed.

-- +goose Up
-- A new nullable column, added bare; its CHECK is NOT VALID, so adding it locks
-- sandbox_sessions briefly without scanning it. The next migration validates it.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS network_request_rules jsonb;
-- +goose StatementBegin
DO $rules$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_sessions'::regclass AND conname = 'sandbox_sessions_network_request_rules_check') THEN
    ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_network_request_rules_check
      CHECK (network_request_rules IS NULL OR jsonb_typeof(network_request_rules) = 'array') NOT VALID;
  END IF;
END
$rules$;
-- +goose StatementEnd
COMMENT ON COLUMN sandbox_sessions.network_request_rules IS
    'ADR-20261226014200 network.request_rules as GET shows them; the enforced copy is sealed in credentials_sealed.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS network_request_rules;
