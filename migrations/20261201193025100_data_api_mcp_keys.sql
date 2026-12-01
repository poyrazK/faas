-- filename: 20261201193025100_data_api_mcp_keys.sql
-- migration-compat: expand
-- ADR-20261129150000: the server key apid sends MCP data tool requests to an
-- app's Data API with, sealed to the account domain. The app's settings hold
-- only the key's SHA-256 (slot m); one row per app while the tools are on.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS data_api_mcp_keys (
 app_id     uuid        PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
 sealed_key bytea       NOT NULL CHECK (octet_length(sealed_key) BETWEEN 1 AND 8192),
 subject    text        NOT NULL DEFAULT '' CHECK (octet_length(subject) <= 255 AND strpos(subject, chr(10)) = 0 AND strpos(subject, chr(13)) = 0),
 read_only  boolean     NOT NULL DEFAULT false,
 updated_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(updated_at))
);
COMMENT ON TABLE data_api_mcp_keys IS
    'ADR-20261129150000 sealed Data API server key (slot m) apid uses for MCP data tools.';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='faas_runtime') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON data_api_mcp_keys TO faas_runtime;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS data_api_mcp_keys;
