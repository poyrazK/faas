-- filename: 20261215173752010_agent_event_subscriptions.sql
-- migration-compat: expand
-- ADR-20261213215500. New tables only. Earlier apid releases ignore them.

-- +goose Up
-- Account-sealed payloads reserve 1024 bytes for the envelope above the plaintext limit.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_event_webhooks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    tool_call_id text NOT NULL CHECK (char_length(tool_call_id) BETWEEN 1 AND 512),
    source text NOT NULL CHECK (source IN ('web-watch', 'external')),
    issued_at timestamptz NOT NULL,
    issuer_org text NOT NULL DEFAULT '',
    issuer_account text NOT NULL DEFAULT '',
    issuer_revision bigint NOT NULL DEFAULT 0,
    expires_at timestamptz NOT NULL CHECK (expires_at > issued_at),
    UNIQUE(endpoint_id, thread_id, tool_call_id)
);
CREATE INDEX IF NOT EXISTS agent_event_webhooks_expiry_idx ON agent_event_webhooks (expires_at);

CREATE TABLE IF NOT EXISTS agent_event_subscriptions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    webhook_id uuid NOT NULL REFERENCES agent_event_webhooks(id) ON DELETE CASCADE,
    tool_call_id text NOT NULL CHECK (char_length(tool_call_id) BETWEEN 1 AND 512),
    event_type text NOT NULL CHECK (char_length(event_type) BETWEEN 1 AND 64),
    watch_id text NOT NULL DEFAULT '' CHECK (char_length(watch_id) <= 36),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at > created_at),
    cancelled_at timestamptz,
    UNIQUE(webhook_id, tool_call_id)
);
CREATE INDEX IF NOT EXISTS agent_event_subscriptions_match_idx ON agent_event_subscriptions
    (webhook_id, event_type, watch_id, expires_at) WHERE cancelled_at IS NULL;

CREATE TABLE IF NOT EXISTS agent_webhook_receipts (
    webhook_id uuid NOT NULL REFERENCES agent_event_webhooks(id) ON DELETE CASCADE,
    event_id text NOT NULL CHECK (char_length(event_id) BETWEEN 1 AND 128),
    subscription_id uuid NOT NULL REFERENCES agent_event_subscriptions(id) ON DELETE CASCADE,
    received_at timestamptz NOT NULL,
    event_body bytea NOT NULL CHECK (octet_length(event_body) BETWEEN 1 AND 3072),
    delivered_at timestamptz,
    PRIMARY KEY(webhook_id, event_id)
);
CREATE INDEX IF NOT EXISTS agent_webhook_receipts_time_idx ON agent_webhook_receipts (received_at);
CREATE INDEX IF NOT EXISTS agent_webhook_receipts_history_idx ON agent_webhook_receipts (subscription_id, received_at DESC);
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS agent_webhook_receipts;
DROP TABLE IF EXISTS agent_event_subscriptions;
DROP TABLE IF EXISTS agent_event_webhooks;
