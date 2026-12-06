-- filename: 20261206152828100_sandbox_browser_dialogs.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- ADR-20261206152828 §2: how a browser session answers its pages'
-- JavaScript dialogs. NULL is auto, as on rows older binaries wrote. The
-- CHECK is added NOT VALID, so adding it locks sandbox_sessions briefly
-- without scanning it, and then validated.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS browser_dialogs text;
-- +goose StatementBegin
DO $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='sandbox_sessions'::regclass AND conname='sandbox_sessions_browser_dialogs_check') THEN
  ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_browser_dialogs_check
   CHECK (browser_dialogs IS NULL OR browser_dialogs IN ('accept', 'dismiss', 'leave')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_browser_dialogs_check;

-- +goose Down
SET lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_browser_dialogs_check;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS browser_dialogs;
