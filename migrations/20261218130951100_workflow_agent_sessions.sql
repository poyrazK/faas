-- filename: 20261218130951100_workflow_agent_sessions.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Each session is a bounded transcript. Only a workflow run ID is kept for
-- unfinished work. Snapshot payloads stay in the sandbox artifact store.
CREATE TABLE IF NOT EXISTS workflow_agent_sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    workflow_name text NOT NULL,
    create_key bytea NOT NULL,
    fingerprint bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    data jsonb NOT NULL,
    UNIQUE (account_id, app_id, workflow_name, create_key)
);
CREATE INDEX IF NOT EXISTS workflow_agent_sessions_expiry ON workflow_agent_sessions (expires_at);
-- Bounds the per-app live-session count that admits a new session.
CREATE INDEX IF NOT EXISTS workflow_agent_sessions_app_expiry ON workflow_agent_sessions (app_id, expires_at);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS workflow_agent_sessions;
