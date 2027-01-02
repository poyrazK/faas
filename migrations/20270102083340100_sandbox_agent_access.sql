-- filename: 20270102083340100_sandbox_agent_access.sql
-- migration-compat: expand
-- ADR-20270101160500: whether the coding agent in a sandbox session is given
-- a briefing, what the session may do to itself, and whose key allowed it.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_agent_access (
    sandbox_id uuid PRIMARY KEY REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    briefing boolean NOT NULL DEFAULT false,
    self_service text[] NOT NULL DEFAULT '{}' CHECK (self_service <@ ARRAY['checkpoint', 'extend', 'ports']::text[]),
    issuer_key_id uuid,
    issued_by_account_session boolean NOT NULL DEFAULT false
);
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON sandbox_agent_access TO faas_runtime;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_agent_access;
