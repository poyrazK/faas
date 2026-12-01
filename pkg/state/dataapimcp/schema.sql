-- Compile-time projection of the tables the Data API MCP key queries read.
-- Runtime schema is owned by migration 20261201175158100 (and, for apps,
-- earlier migrations). This file never executes against a database.
CREATE TABLE apps (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 deleted_at timestamptz
);
CREATE TABLE data_api_mcp_keys (
 app_id uuid PRIMARY KEY,
 sealed_key bytea NOT NULL,
 subject text NOT NULL DEFAULT '',
 read_only boolean NOT NULL DEFAULT false,
 updated_at timestamptz NOT NULL DEFAULT now()
);
