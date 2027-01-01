-- filename: 20270101071451593_sandbox_mcp.sql
-- migration-compat: expand
-- ADR-20261231093237: the account's MCP servers a sandbox session may call
-- through its gateway, whose key allowed it, and the session's calls today.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_mcp_grants (
    sandbox_id uuid PRIMARY KEY REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    servers jsonb NOT NULL CHECK (jsonb_typeof(servers) = 'array' AND jsonb_array_length(servers) BETWEEN 1 AND 32),
    calls_per_day integer NOT NULL DEFAULT 0 CHECK (calls_per_day >= 0),
    issuer_key_id uuid,
    issued_by_account_session boolean NOT NULL DEFAULT false,
    calls_day date NOT NULL DEFAULT CURRENT_DATE,
    calls_count integer NOT NULL DEFAULT 0 CHECK (calls_count >= 0),
    refused_calls bigint NOT NULL DEFAULT 0 CHECK (refused_calls >= 0)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_mcp_grants;
