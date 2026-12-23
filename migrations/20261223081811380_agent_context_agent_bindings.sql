-- filename: 20261223081811380_agent_context_agent_bindings.sql
-- migration-compat: expand
-- ADR-20261218233807 amendment 10: the context package a hosted agent's
-- model calls get (version 0 is live), as agent_context_bindings does for an
-- app. It belongs to the agent, not a version, so a new version keeps it.
-- apid writes, outboundd reads.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_context_agent_bindings (
    agent_id   uuid PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    package    text NOT NULL CHECK (package ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    version    integer NOT NULL DEFAULT 0 CHECK (version >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_context_agent_bindings_account_idx ON agent_context_agent_bindings (account_id);
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_context_agent_bindings;
