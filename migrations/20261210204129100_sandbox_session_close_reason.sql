-- filename: 20261210204129100_sandbox_session_close_reason.sql
-- migration-compat: expand

-- +goose Up
-- New nullable columns on sandbox_sessions, added bare; their CHECKs are NOT
-- VALID, so adding them locks sandbox_sessions briefly without scanning it.
-- 20261210204129200 validates them.
SET LOCAL lock_timeout = '5s';
-- ADR-20261209153953 amendment 1: why apid asked agentd to close a running or
-- paused session (a revoked or expired key, an exhausted agent budget). The
-- session's end records them as its outcome; NULL is an ordinary close.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS close_reason_code text;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS close_reason_message text;
-- +goose StatementBegin
DO $close_reason$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_sessions'::regclass AND conname = 'sandbox_sessions_close_reason_code_check') THEN
    ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_close_reason_code_check
      CHECK (close_reason_code IS NULL OR close_reason_code ~ '^[a-z][a-z0-9_]{0,63}$') NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_sessions'::regclass AND conname = 'sandbox_sessions_close_reason_message_check') THEN
    ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_close_reason_message_check
      CHECK (close_reason_message IS NULL OR length(close_reason_message) <= 1024) NOT VALID;
  END IF;
END
$close_reason$;
-- +goose StatementEnd
COMMENT ON COLUMN sandbox_sessions.close_reason_code IS
    'ADR-20261209153953 amendment 1: the outcome code a requested close records (key_revoked, budget_exhausted); NULL for an ordinary close. apid writes it with close_requested_at.';
COMMENT ON COLUMN sandbox_sessions.close_reason_message IS
    'ADR-20261209153953 amendment 1: the outcome message a requested close records with close_reason_code.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS close_reason_message;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS close_reason_code;
