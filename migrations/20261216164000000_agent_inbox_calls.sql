-- filename: 20261216164000000_agent_inbox_calls.sql
-- migration-compat: expand
-- A hosted operation that replies later owns its wire ID before dispatch.
-- Store the grant's identity and a fingerprint, never the URL or arguments.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_inbox_calls (
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    reply_key text NOT NULL CHECK (octet_length(reply_key) BETWEEN 1 AND 128),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    operation text NOT NULL,
    tool_call_id text NOT NULL,
    request_digest text NOT NULL CHECK (length(request_digest) = 64),
    issued_at timestamptz NOT NULL,
    issuer_org text NOT NULL,
    issuer_account text NOT NULL,
    issuer_revision bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (endpoint_id, reply_key)
);
CREATE INDEX IF NOT EXISTS agent_inbox_calls_account_idx ON agent_inbox_calls(account_id);
CREATE INDEX IF NOT EXISTS agent_inbox_calls_cleanup_idx ON agent_inbox_calls(created_at);
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_inbox_calls;
