-- filename: 20261205155033100_data_api_mcp_agent_scopes.sql
-- migration-compat: expand
-- ADR-20261205134954: per-agent scopes for a Data API's MCP data tools. One
-- row per API and connected agent (the API key it uses); the scopes go with
-- the MCP key when the owner turns the tools off. agents_only_listed refuses
-- agent credentials without a scope.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE data_api_mcp_keys ADD COLUMN IF NOT EXISTS agents_only_listed boolean NOT NULL DEFAULT false;
CREATE TABLE IF NOT EXISTS data_api_mcp_agent_scopes (
 app_id        uuid        NOT NULL REFERENCES data_api_mcp_keys(app_id) ON DELETE CASCADE,
 connection_id uuid        NOT NULL,
 name          text        NOT NULL CHECK (name ~ '^[a-z][a-z0-9-]{0,62}$'),
 relations     text[]      NOT NULL DEFAULT '{}' CHECK (cardinality(relations) <= 50),
 functions     text[]      NOT NULL DEFAULT '{}' CHECK (cardinality(functions) <= 50),
 subject       text        NOT NULL DEFAULT '' CHECK (octet_length(subject) <= 255 AND strpos(subject, chr(10)) = 0 AND strpos(subject, chr(13)) = 0),
 read_only     boolean     NOT NULL DEFAULT false,
 created_at    timestamptz NOT NULL DEFAULT now() CHECK (isfinite(created_at)),
 updated_at    timestamptz NOT NULL DEFAULT now() CHECK (isfinite(updated_at)),
 PRIMARY KEY (app_id, connection_id),
 UNIQUE (app_id, name)
);
COMMENT ON TABLE data_api_mcp_agent_scopes IS
    'ADR-20261205134954 per-agent limits (tables, functions, subject, read-only) on a Data API''s MCP data tools.';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='faas_runtime') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON data_api_mcp_agent_scopes TO faas_runtime;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS data_api_mcp_agent_scopes;
ALTER TABLE data_api_mcp_keys DROP COLUMN IF EXISTS agents_only_listed;
