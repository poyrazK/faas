-- migration-compat: expand
-- ADR-20261217111000. Durable receipts for groups of existing artifact import actions.
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS agent_object_import_batches (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL,
    inbox_app_id uuid NOT NULL,
    org_id uuid,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    issuer_org text NOT NULL,
    issuer_account text NOT NULL,
    issuer_revision bigint NOT NULL,
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) BETWEEN 1 AND 512),
    request_sha256 bytea NOT NULL CHECK (octet_length(request_sha256)=32),
    session_id uuid NOT NULL,
    items bytea CHECK (octet_length(items)<=4096),
    expires_at timestamptz NOT NULL,
    UNIQUE (endpoint_id,thread_id,tool_call_id)
);
CREATE INDEX IF NOT EXISTS agent_object_import_batches_expiry_idx ON agent_object_import_batches(expires_at,id);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE agent_object_import_batches;
