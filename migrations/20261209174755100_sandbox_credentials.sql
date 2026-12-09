-- filename: 20261209174755100_sandbox_credentials.sql
-- migration-compat: expand

-- +goose Up
-- New nullable columns on sandbox_sessions, added bare; their CHECKs are NOT
-- VALID, so adding them locks sandbox_sessions briefly without scanning it.
-- 20261209174755200 validates them.
SET LOCAL lock_timeout = '5s';
-- ADR-20261208174206 §6: a session's brokered credentials. apid is the only
-- writer. credentials_sealed holds the values and the session's broker CA,
-- sealed to the fleet recipient and bound to credentials_set, a UUID apid
-- draws at admission that a fork keeps; only vmmd opens it. credentials
-- holds what GET shows: each credential's variable, hosts, header and query
-- names, placeholder and source, never a value.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS credentials_sealed bytea;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS credentials_set uuid;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS credentials jsonb;
-- +goose StatementBegin
DO $credentials$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_sessions'::regclass AND conname = 'sandbox_sessions_credentials_sealed_check') THEN
    ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_credentials_sealed_check
      CHECK (credentials_sealed IS NULL OR octet_length(credentials_sealed) BETWEEN 1 AND 262144) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_sessions'::regclass AND conname = 'sandbox_sessions_credentials_check') THEN
    ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_credentials_check
      CHECK (credentials IS NULL OR jsonb_typeof(credentials) = 'array') NOT VALID;
  END IF;
END
$credentials$;
-- +goose StatementEnd
COMMENT ON COLUMN sandbox_sessions.credentials_sealed IS
    'ADR-20261208174206 the brokered credentials and broker CA, sealed to the fleet recipient bound to credentials_set; only vmmd opens it.';
COMMENT ON COLUMN sandbox_sessions.credentials_set IS
    'ADR-20261208174206 the credential set id the sealed credentials are bound to; a fork keeps its source''s.';
COMMENT ON COLUMN sandbox_sessions.credentials IS
    'ADR-20261208174206 the brokered credentials as GET shows them: variable, hosts, header and query names, placeholder, source; never a value.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS credentials;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS credentials_set;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS credentials_sealed;
