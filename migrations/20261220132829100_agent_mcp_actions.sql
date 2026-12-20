-- filename: 20261220132829100_agent_mcp_actions.sql
-- migration-compat: expand
-- ADR-20261215203446. A guided connection delegates to exactly one inbox.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_mcp_bindings (
    account_id uuid NOT NULL,
    connection_id uuid NOT NULL,
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    binding_sha256 text NOT NULL CHECK (binding_sha256 ~ '^[0-9a-f]{64}$'),
    tools text[] NOT NULL CHECK (cardinality(tools) BETWEEN 1 AND 32),
    PRIMARY KEY (account_id, connection_id),
    FOREIGN KEY (account_id, connection_id) REFERENCES tool_oauth_connections(account_id,id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_mcp_bindings_endpoint ON agent_mcp_bindings(endpoint_id, connection_id);

CREATE TABLE IF NOT EXISTS agent_mcp_actions (
    account_id uuid NOT NULL,
    id uuid NOT NULL,
    connection_id uuid NOT NULL,
    request_key text NOT NULL CHECK (request_key ~ '^[0-9a-f]{64}$'),
    request_sha256 text NOT NULL CHECK (request_sha256 ~ '^[0-9a-f]{64}$'),
    sealed_request bytea NOT NULL CHECK (octet_length(sealed_request) BETWEEN 1 AND 65536),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','denied','dispatching','failed','completed','tool_error','unknown')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL,
    decided_at timestamptz,
    sealed_result bytea CHECK (octet_length(sealed_result) BETWEEN 1 AND 65536),
    PRIMARY KEY (account_id, id),
    UNIQUE (account_id, request_key),
    FOREIGN KEY (account_id,connection_id) REFERENCES agent_mcp_bindings(account_id,connection_id) ON DELETE CASCADE,
    CHECK ((status = 'pending') = (decided_at IS NULL)),
    CHECK (isfinite(expires_at) AND expires_at > created_at)
);
CREATE INDEX IF NOT EXISTS agent_mcp_actions_account_created ON agent_mcp_actions(account_id,created_at);
CREATE INDEX IF NOT EXISTS agent_mcp_actions_connection ON agent_mcp_actions(account_id,connection_id);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE agent_mcp_actions;
DROP TABLE agent_mcp_bindings;
