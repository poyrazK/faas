-- filename: 20261217122042040_agent_handoffs.sql
-- migration-compat: expand
-- ADR-20261214085700. One row owns both the state transition and its pending delivery.
-- +goose Up
-- Account-sealed payloads reserve 1024 bytes for the envelope above the plaintext limit.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_handoffs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    org_id uuid,
    sender_app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    sender_app text NOT NULL,
    sender_endpoint uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    sender_thread text NOT NULL CHECK (char_length(sender_thread) BETWEEN 1 AND 64),
    sender_call text NOT NULL CHECK (char_length(sender_call) BETWEEN 1 AND 512),
    sender_issued_at timestamptz NOT NULL,
    sender_org text NOT NULL DEFAULT '',
    sender_account text NOT NULL DEFAULT '',
    sender_revision bigint NOT NULL DEFAULT 0,
    recipient_app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    recipient_app text NOT NULL,
    recipient_endpoint uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    recipient_call text NOT NULL DEFAULT '',
    recipient_issued_at timestamptz,
    recipient_org text NOT NULL DEFAULT '',
    recipient_account text NOT NULL DEFAULT '',
    recipient_revision bigint NOT NULL DEFAULT 0,
    request_body bytea NOT NULL CHECK (octet_length(request_body) BETWEEN 1 AND 2304),
    result_body bytea CHECK (octet_length(result_body) BETWEEN 1 AND 2304),
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','accepted','completed','cancelled','expired')),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at > created_at AND expires_at <= created_at + interval '24 hours'),
    accepted_at timestamptz,
    finished_at timestamptz,
    next_attempt_at timestamptz,
    UNIQUE (sender_endpoint, sender_thread, sender_call),
    CHECK (sender_app_id <> recipient_app_id),
    CHECK ((state IN ('completed','expired','cancelled')) = (finished_at IS NOT NULL)),
    CHECK ((state = 'completed') = (result_body IS NOT NULL)),
    CHECK ((accepted_at IS NOT NULL) = (recipient_issued_at IS NOT NULL AND recipient_call <> '')),
    CHECK (state NOT IN ('accepted','completed') OR accepted_at IS NOT NULL)
);

CREATE INDEX IF NOT EXISTS agent_handoffs_account_idx ON agent_handoffs (account_id, created_at);
CREATE INDEX IF NOT EXISTS agent_handoffs_expiry_idx ON agent_handoffs (expires_at) WHERE finished_at IS NULL;
CREATE INDEX IF NOT EXISTS agent_handoffs_delivery_idx ON agent_handoffs (next_attempt_at) WHERE next_attempt_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_handoffs_gc_idx ON agent_handoffs (finished_at) WHERE finished_at IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS agent_handoffs;
