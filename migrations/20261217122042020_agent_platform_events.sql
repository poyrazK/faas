-- filename: 20261217122042020_agent_platform_events.sql
-- migration-compat: expand
-- ADR-20261214074800. An agent is an independent subscriber, even when
-- the event has no HTTP or workflow recipients.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_platform_subscriptions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    inbox_app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    org_id uuid,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    tool_call_id text NOT NULL CHECK (char_length(tool_call_id) BETWEEN 1 AND 512),
    source text NOT NULL,
    event_type text NOT NULL,
    issued_at timestamptz NOT NULL,
    issuer_org text NOT NULL DEFAULT '',
    issuer_account text NOT NULL DEFAULT '',
    issuer_revision bigint NOT NULL DEFAULT 0,
    expires_at timestamptz NOT NULL,
    cancelled_at timestamptz,
    UNIQUE (endpoint_id, thread_id, tool_call_id)
);

CREATE TABLE IF NOT EXISTS agent_platform_receipts (
    subscription_id uuid NOT NULL REFERENCES agent_platform_subscriptions(id) ON DELETE CASCADE,
    event_id text NOT NULL,
    event_body bytea NOT NULL,
    received_at timestamptz NOT NULL,
    next_attempt_at timestamptz NOT NULL,
    attempts integer NOT NULL DEFAULT 0,
    delivered_at timestamptz,
    PRIMARY KEY (subscription_id, event_id)
);

CREATE INDEX IF NOT EXISTS agent_platform_match_idx ON agent_platform_subscriptions
    (account_id, source, event_type, app_id, expires_at) WHERE cancelled_at IS NULL;
CREATE INDEX IF NOT EXISTS agent_platform_expiry_idx ON agent_platform_subscriptions (expires_at);
CREATE INDEX IF NOT EXISTS agent_platform_due_idx ON agent_platform_receipts (next_attempt_at) WHERE delivered_at IS NULL;
CREATE INDEX IF NOT EXISTS agent_platform_history_idx ON agent_platform_receipts (subscription_id, received_at DESC);
CREATE INDEX IF NOT EXISTS agent_platform_gc_idx ON agent_platform_receipts (received_at);

-- Restrict both capture and delivery to live production apps in the
-- original namespace. Also recheck this scope for list and history reads.
CREATE OR REPLACE VIEW agent_platform_current AS
SELECT s.*, a.slug AS app_slug
FROM agent_platform_subscriptions s
JOIN managed_realtime_endpoints e ON e.id = s.endpoint_id AND e.account_id = s.account_id
    AND e.app_id = s.inbox_app_id AND e.enabled
JOIN apps a ON a.id = s.app_id AND a.account_id = s.account_id AND a.status <> 'deleted'
JOIN apps dest ON dest.id = s.inbox_app_id AND dest.account_id = s.account_id AND dest.status <> 'deleted'
WHERE a.org_id IS NOT DISTINCT FROM s.org_id AND dest.org_id IS NOT DISTINCT FROM s.org_id
    AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies p WHERE p.app_id IN (s.inbox_app_id, s.app_id))
    AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations r
        WHERE r.endpoint_id = s.endpoint_id AND r.thread_id = s.thread_id AND r.revoked_at >= s.issued_at);
-- +goose StatementEnd

-- +goose Down
DROP VIEW IF EXISTS agent_platform_current;
DROP TABLE IF EXISTS agent_platform_receipts;
DROP TABLE IF EXISTS agent_platform_subscriptions;
