-- filename: 20261218222958200_data_api_mcp_environment_keys.sql
-- migration-compat: expand
-- ADR-590 amendment 2026-12-18 (slice 4B): a stage's Data API gets its own
-- MCP key and agent scopes, so a stage never acts with production's key.
-- Production's key stays in data_api_mcp_keys; these hold one row per app and
-- stage environment. Side tables, not a new column: data_api_mcp_keys is keyed
-- by app_id alone and release N-1 upserts on it.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS data_api_mcp_environment_keys (
 app_id             uuid        NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
 environment_id     uuid        NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
 sealed_key         bytea       NOT NULL CHECK (octet_length(sealed_key) BETWEEN 1 AND 8192),
 subject            text        NOT NULL DEFAULT '' CHECK (octet_length(subject) <= 255 AND strpos(subject, chr(10)) = 0 AND strpos(subject, chr(13)) = 0),
 read_only          boolean     NOT NULL DEFAULT false,
 agents_only_listed boolean     NOT NULL DEFAULT false,
 updated_at         timestamptz NOT NULL DEFAULT now() CHECK (isfinite(updated_at)),
 PRIMARY KEY (app_id, environment_id)
);
CREATE INDEX IF NOT EXISTS data_api_mcp_environment_keys_environment_idx ON data_api_mcp_environment_keys (environment_id);
COMMENT ON TABLE data_api_mcp_environment_keys IS
    'ADR-590 am. 2026-12-18: sealed Data API server key (slot m) apid uses for MCP data tools on a stage environment''s copy of the app.';
CREATE TABLE IF NOT EXISTS data_api_mcp_environment_agent_scopes (
 app_id         uuid        NOT NULL,
 environment_id uuid        NOT NULL,
 connection_id  uuid        NOT NULL,
 name           text        NOT NULL CHECK (name ~ '^[a-z][a-z0-9-]{0,62}$'),
 relations      text[]      NOT NULL DEFAULT '{}' CHECK (cardinality(relations) <= 50),
 functions      text[]      NOT NULL DEFAULT '{}' CHECK (cardinality(functions) <= 50),
 subject        text        NOT NULL DEFAULT '' CHECK (octet_length(subject) <= 255 AND strpos(subject, chr(10)) = 0 AND strpos(subject, chr(13)) = 0),
 read_only      boolean     NOT NULL DEFAULT false,
 created_at     timestamptz NOT NULL DEFAULT now() CHECK (isfinite(created_at)),
 updated_at     timestamptz NOT NULL DEFAULT now() CHECK (isfinite(updated_at)),
 PRIMARY KEY (app_id, environment_id, connection_id),
 UNIQUE (app_id, environment_id, name),
 FOREIGN KEY (app_id, environment_id) REFERENCES data_api_mcp_environment_keys(app_id, environment_id) ON DELETE CASCADE
);
COMMENT ON TABLE data_api_mcp_environment_agent_scopes IS
    'ADR-590 am. 2026-12-18: per-agent limits on a stage environment''s Data API MCP data tools.';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='faas_runtime') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON data_api_mcp_environment_keys, data_api_mcp_environment_agent_scopes TO faas_runtime;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS data_api_mcp_environment_agent_scopes;
DROP TABLE IF EXISTS data_api_mcp_environment_keys;
