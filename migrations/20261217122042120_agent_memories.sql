-- filename: 20261217122042120_agent_memories.sql
-- migration-compat: expand
-- ADR-20261214191500. Scoped JSON memory for hosted agents.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_memories (
    version uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    org_id uuid,
    scope text NOT NULL CHECK (scope IN ('thread','agent','project')),
    app_id uuid REFERENCES apps(id) ON DELETE CASCADE,
    endpoint_id uuid REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL DEFAULT '' CHECK (char_length(thread_id) <= 64),
    project_id uuid,
    memory_key text NOT NULL CHECK (memory_key ~ '^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$'),
    value jsonb NOT NULL CHECK (octet_length(value::text) <= 2048),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz,
    CHECK ((scope = 'thread' AND app_id IS NOT NULL AND endpoint_id IS NOT NULL AND thread_id <> '' AND project_id IS NULL)
        OR (scope = 'agent' AND app_id IS NOT NULL AND endpoint_id IS NULL AND thread_id = '' AND project_id IS NULL)
        OR (scope = 'project' AND app_id IS NULL AND endpoint_id IS NULL AND thread_id = '' AND project_id IS NOT NULL AND org_id IS NOT NULL)),
    UNIQUE NULLS NOT DISTINCT (account_id, org_id, scope, app_id, endpoint_id, thread_id, project_id, memory_key)
);
CREATE INDEX IF NOT EXISTS agent_memories_expiry_idx ON agent_memories(expires_at) WHERE expires_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_memories_app_idx ON agent_memories(app_id) WHERE app_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_memories_endpoint_idx ON agent_memories(endpoint_id) WHERE endpoint_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_memories_project_idx ON agent_memories(project_id) WHERE project_id IS NOT NULL;

-- A retry can recover the original mutation receipt without retaining the value.
CREATE TABLE IF NOT EXISTS agent_memory_calls (
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) BETWEEN 1 AND 512),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    request_hash bytea NOT NULL CHECK (octet_length(request_hash)=32),
    receipt bytea NOT NULL CHECK (octet_length(receipt) BETWEEN 1 AND 1024),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (endpoint_id,thread_id,tool_call_id)
);
CREATE INDEX IF NOT EXISTS agent_memory_calls_account_idx ON agent_memory_calls(account_id,created_at);
CREATE INDEX IF NOT EXISTS agent_memory_calls_expiry_idx ON agent_memory_calls(created_at);
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_memory_calls;
DROP TABLE IF EXISTS agent_memories;
