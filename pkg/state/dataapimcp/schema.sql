-- Compile-time projection of the tables the Data API MCP key queries read.
-- Runtime schema is owned by migration 20261201193025100 (and, for apps,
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
-- Migration 20261205183434100 (ADR-20261205134954).
ALTER TABLE data_api_mcp_keys ADD COLUMN agents_only_listed boolean NOT NULL DEFAULT false;
CREATE TABLE data_api_mcp_agent_scopes (
 app_id uuid NOT NULL,
 connection_id uuid NOT NULL,
 name text NOT NULL,
 relations text[] NOT NULL DEFAULT '{}',
 functions text[] NOT NULL DEFAULT '{}',
 subject text NOT NULL DEFAULT '',
 read_only boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (app_id, connection_id),
 UNIQUE (app_id, name)
);
-- Migration 20261218195159200 (ADR-590 amendment 2026-12-18): stage keys.
CREATE TABLE project_environments (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 project_id uuid NOT NULL
);
ALTER TABLE apps ADD COLUMN project_id uuid;
CREATE TABLE data_api_mcp_environment_keys (
 app_id uuid NOT NULL,
 environment_id uuid NOT NULL,
 sealed_key bytea NOT NULL,
 subject text NOT NULL DEFAULT '',
 read_only boolean NOT NULL DEFAULT false,
 agents_only_listed boolean NOT NULL DEFAULT false,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (app_id, environment_id)
);
CREATE TABLE data_api_mcp_environment_agent_scopes (
 app_id uuid NOT NULL,
 environment_id uuid NOT NULL,
 connection_id uuid NOT NULL,
 name text NOT NULL,
 relations text[] NOT NULL DEFAULT '{}',
 functions text[] NOT NULL DEFAULT '{}',
 subject text NOT NULL DEFAULT '',
 read_only boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (app_id, environment_id, connection_id),
 UNIQUE (app_id, environment_id, name)
);
