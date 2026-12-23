-- filename: 20261217122042050_agent_human_inputs.sql
-- migration-compat: expand
-- ADR-20261214104700. One request owns its terminal result and delivery lease.
-- +goose Up
-- Account-sealed payloads reserve 1024 bytes for the envelope above the plaintext limit.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_human_inputs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    org_id uuid,
    app_slug text NOT NULL,
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) BETWEEN 1 AND 512),
    issued_at timestamptz NOT NULL,
    issuer_org text NOT NULL,
    issuer_account text NOT NULL,
    issuer_revision bigint NOT NULL,
    definition bytea NOT NULL CHECK (octet_length(definition) BETWEEN 1 AND 2624),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at > created_at AND expires_at <= created_at + interval '24 hours'),
    registered boolean NOT NULL DEFAULT false,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','answered','cancelled','expired')),
    answer bytea CHECK (octet_length(answer) BETWEEN 1 AND 2144),
    answered_by text,
    closed_at timestamptz,
    next_attempt_at timestamptz,
    UNIQUE (endpoint_id, thread_id, tool_call_id),
    CHECK ((state = 'pending') = (closed_at IS NULL)),
    CHECK ((state = 'answered') = (answer IS NOT NULL)),
    CHECK ((state = 'answered') = (answered_by IS NOT NULL)),
    CHECK (state <> 'answered' OR registered)
);

CREATE INDEX IF NOT EXISTS agent_human_input_account ON agent_human_inputs (account_id, created_at);
CREATE INDEX IF NOT EXISTS agent_human_input_pending ON agent_human_inputs (account_id, expires_at) WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS agent_human_input_expire ON agent_human_inputs (expires_at) WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS agent_human_input_due ON agent_human_inputs (next_attempt_at) WHERE next_attempt_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_human_input_gc ON agent_human_inputs (closed_at) WHERE closed_at IS NOT NULL;

-- Never surface a pending question after a transfer or thread revocation.
CREATE OR REPLACE VIEW agent_live_inputs AS
 SELECT i.id FROM agent_human_inputs i
 JOIN managed_realtime_endpoints e ON e.id=i.endpoint_id AND e.app_id=i.app_id AND e.account_id=i.account_id AND e.enabled
 JOIN apps a ON a.id=i.app_id AND a.account_id=i.account_id AND a.org_id IS NOT DISTINCT FROM i.org_id
 WHERE a.status <> 'deleted' AND a.slug=i.app_slug AND a.preview_of_slug IS NULL
 AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies p WHERE p.app_id=i.app_id)
 AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations r WHERE r.endpoint_id=i.endpoint_id
     AND r.thread_id=i.thread_id AND r.revoked_at >= i.issued_at);
-- +goose StatementEnd

-- +goose Down
DROP VIEW IF EXISTS agent_live_inputs;
DROP TABLE IF EXISTS agent_human_inputs;
