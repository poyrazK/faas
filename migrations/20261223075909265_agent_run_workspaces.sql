-- filename: 20261223075909265_agent_run_workspaces.sql
-- migration-compat: expand

-- +goose Up
-- The new column locks agent_versions briefly; a constant default adds it
-- without rewriting the table.
SET LOCAL lock_timeout = '5s';

-- ADR-20261223080000: a version opts its runs into keeping their workspace,
-- so a follow-up run can continue one. Off by default.
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS keep_workspace boolean NOT NULL DEFAULT false;

-- No foreign keys: the row names an object in the artifact store, so it must
-- outlive its run and account until agentd has deleted that object. Every
-- row expires within api.AgentRunWorkspaceRetentionDays.
CREATE TABLE IF NOT EXISTS agent_run_workspaces (
    run_id      uuid PRIMARY KEY,
    account_id  uuid NOT NULL,
    status      text NOT NULL CHECK (status IN ('saving', 'kept', 'not_kept')),
    reason      text CHECK (char_length(reason) BETWEEN 1 AND 64),
    storage_key text CHECK (char_length(storage_key) BETWEEN 1 AND 512),
    sha256      text CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size_bytes  bigint CHECK (size_bytes > 0),
    has_session boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL,
    CONSTRAINT agent_run_workspaces_kept_check CHECK (
        status <> 'kept' OR (storage_key IS NOT NULL AND sha256 IS NOT NULL AND size_bytes IS NOT NULL)),
    CONSTRAINT agent_run_workspaces_refusal_check CHECK ((status = 'not_kept') = (reason IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS agent_run_workspaces_expires_idx ON agent_run_workspaces (expires_at);
CREATE INDEX IF NOT EXISTS agent_run_workspaces_account_idx ON agent_run_workspaces (account_id, created_at) WHERE status = 'kept';
COMMENT ON TABLE agent_run_workspaces IS
    'ADR-20261223080000: the workspace a finished run left for a follow-up run, or why it left none.';

CREATE TABLE IF NOT EXISTS agent_run_continuations (
    run_id      uuid PRIMARY KEY REFERENCES agent_runs (id) ON DELETE CASCADE,
    account_id  uuid NOT NULL,
    from_run_id uuid NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_run_continuations_self_check CHECK (run_id <> from_run_id)
);
CREATE INDEX IF NOT EXISTS agent_run_continuations_from_idx ON agent_run_continuations (from_run_id);
COMMENT ON TABLE agent_run_continuations IS
    'ADR-20261223080000: the finished run a run continues.';

-- +goose Down
DROP TABLE IF EXISTS agent_run_continuations;
DROP TABLE IF EXISTS agent_run_workspaces;
ALTER TABLE agent_versions DROP COLUMN IF EXISTS keep_workspace;
