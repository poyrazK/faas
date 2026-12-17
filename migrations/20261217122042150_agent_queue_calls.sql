-- filename: 20261217122042150_agent_queue_calls.sql
-- migration-compat: expand
-- ADR-20261214193800. RAP idempotency and suspended claims on production pull queues.
-- +goose Up
-- Account-sealed payloads reserve 1024 bytes for the envelope above the plaintext limit.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_queue_calls (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL,
    org_id uuid,
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) BETWEEN 1 AND 512),
    binding_id uuid NOT NULL REFERENCES queue_bindings(id) ON DELETE CASCADE,
    queue_name text NOT NULL,
    operation text NOT NULL CHECK (operation IN ('enqueue','claim_work','extend_work','complete_work','retry_work')),
    issued_at timestamptz NOT NULL,
    request_hash bytea NOT NULL CHECK (octet_length(request_hash)=32),
    routing bytea NOT NULL CHECK (octet_length(routing) BETWEEN 1 AND 2048),
    wait_until timestamptz,
    next_attempt_at timestamptz,
    receipt bytea CHECK (octet_length(receipt) BETWEEN 1 AND 2048),
    lease_fingerprint bytea CHECK (octet_length(lease_fingerprint)=32),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (endpoint_id,thread_id,tool_call_id),
    CHECK (operation='claim_work' OR (wait_until IS NULL AND next_attempt_at IS NULL AND lease_fingerprint IS NULL))
);
CREATE INDEX IF NOT EXISTS agent_queue_calls_wait_idx ON agent_queue_calls(next_attempt_at,id) WHERE next_attempt_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_queue_calls_account_idx ON agent_queue_calls(account_id,created_at);
CREATE INDEX IF NOT EXISTS agent_queue_calls_binding_idx ON agent_queue_calls(binding_id);
CREATE INDEX IF NOT EXISTS agent_queue_calls_cleanup_idx ON agent_queue_calls(created_at);
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_queue_calls;
