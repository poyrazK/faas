-- filename: 20261216144000000_agent_inbox_payloads.sql
-- migration-compat: expand
-- ADR-20261030125501. Realtime history and the trigger ledger carry only
-- a random reference. The account-domain envelope stays on the control plane.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_inbox_payloads (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    body bytea NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 8192),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS agent_inbox_payloads_account_idx ON agent_inbox_payloads(account_id);
CREATE INDEX IF NOT EXISTS agent_inbox_payloads_app_idx ON agent_inbox_payloads(app_id);
CREATE INDEX IF NOT EXISTS agent_inbox_payloads_endpoint_idx ON agent_inbox_payloads(endpoint_id);
CREATE INDEX IF NOT EXISTS agent_inbox_payloads_cleanup_idx ON agent_inbox_payloads(created_at);
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_inbox_payloads;
