-- filename: 20261219211018100_sandbox_static_egress.sql
-- migration-compat: expand

-- +goose Up
-- A new column added without rewriting rows; its CHECK is NOT VALID, so
-- adding it locks the table briefly without scanning it. 20261219211018200
-- validates it. The inventory's kind is 20261219211018150, apart, so the
-- agent store tests that build sandbox_sessions alone can apply this one.
SET LOCAL lock_timeout = '5s';
-- ADR-20261220090000 §1: the static egress a sandbox session asked for.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS static_egress text;
-- +goose StatementBegin
DO $static$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_sessions'::regclass AND conname = 'sandbox_sessions_static_egress_check') THEN
    ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_static_egress_check
      CHECK (static_egress IS NULL OR static_egress IN ('shared', 'dedicated')) NOT VALID;
  END IF;
END
$static$;
-- +goose StatementEnd
COMMENT ON COLUMN sandbox_sessions.static_egress IS
    'ADR-20261220090000 shared or dedicated: the session runs only on the nodes holding its static egress address; NULL leaves from any node.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_static_egress_check;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS static_egress;
