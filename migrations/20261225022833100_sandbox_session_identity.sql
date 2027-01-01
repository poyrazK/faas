-- filename: 20261225022833100_sandbox_session_identity.sql
-- migration-compat: expand
-- ADR-20261223213000: the name an ephemeral sandbox session's OIDC identity
-- tokens carry in their subject; NULL for a session that can mint none.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS identity_name text;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_sessions'::regclass AND conname = 'sandbox_sessions_identity_name_chk') THEN
  ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_identity_name_chk CHECK (
    identity_name IS NULL OR (kind = 'ephemeral' AND identity_name ~ '^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$')
  ) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_identity_name_chk;
-- +goose StatementEnd

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS identity_name;
-- +goose StatementEnd
