-- filename: 20261217122042160_agent_work_results.sql
-- migration-compat: expand
-- ADR-20261214201500. Producer-scoped results and durable waits.
-- +goose Up
-- Account-sealed payloads reserve 1024 bytes for the envelope above the plaintext limit.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_work_items (
    message_id uuid PRIMARY KEY,
    producer_id uuid NOT NULL REFERENCES agent_queue_calls(id) ON DELETE CASCADE,
    position_index integer NOT NULL CHECK (position_index BETWEEN 1 AND 16),
    result_data bytea CHECK (octet_length(result_data) BETWEEN 1 AND 2048),
    artifact_ids uuid[] NOT NULL DEFAULT '{}' CHECK (cardinality(artifact_ids)<=4),
    finished_at timestamptz,
    UNIQUE(producer_id,position_index)
);

-- Results follow their producer's retry window. Parked waits and cancellation
-- receipts keep the call identity even if the producer record expires.
CREATE TABLE IF NOT EXISTS agent_result_calls (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) BETWEEN 1 AND 512),
    operation text NOT NULL CHECK (operation IN ('wait_for_results','cancel_batch')),
    issued_at timestamptz NOT NULL,
    request_hash bytea NOT NULL CHECK (octet_length(request_hash)=32),
    routing bytea NOT NULL CHECK (octet_length(routing) BETWEEN 1 AND 4096),
    wait_until timestamptz,
    next_attempt_at timestamptz,
    receipt bytea CHECK (octet_length(receipt) BETWEEN 1 AND 2048),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(endpoint_id,thread_id,tool_call_id),
    CHECK (operation='wait_for_results' OR (wait_until IS NULL AND next_attempt_at IS NULL))
);
CREATE INDEX IF NOT EXISTS agent_result_calls_due_idx ON agent_result_calls(next_attempt_at,id) WHERE next_attempt_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_result_calls_account_idx ON agent_result_calls(account_id,created_at);
CREATE INDEX IF NOT EXISTS agent_result_calls_cleanup_idx ON agent_result_calls(created_at);
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_result_calls;
DROP TABLE IF EXISTS agent_work_items;
