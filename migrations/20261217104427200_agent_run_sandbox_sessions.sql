-- filename: 20261217104427200_agent_run_sandbox_sessions.sql
-- migration-compat: expand
-- ADR-20261027090016 amendment 4, rollout step 5: an agent run drives a
-- sandbox session through the capability gateway, one action per call
-- (gregale_browser, then gregale_sandbox and gregale_desktop). apid admits
-- the session an opening call asks for and links it here to the run and the
-- gateway's call ID. The link says whose the session is: only that run acts
-- on it, and it closes when the run ends. One session per (run, call), so a
-- retried open finds its session. The session's actions are sandbox_actions
-- rows with an idempotency key, as the HTTP API's are. Nothing reads or
-- writes the table until a gateway tool that opens sessions is switched on.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_run_sandbox_sessions (
    sandbox_id uuid PRIMARY KEY REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    run_id     uuid NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    call_id    text NOT NULL CHECK (char_length(call_id) BETWEEN 1 AND 512),
    tool       text NOT NULL CHECK (tool IN ('gregale_browser', 'gregale_sandbox', 'gregale_desktop')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (run_id, call_id)
);
COMMENT ON TABLE agent_run_sandbox_sessions IS
    'ADR-20261027090016 amendment 4 links written by apid: the agent run that opened a sandbox session through the capability gateway, and the call that opened it.';
-- +goose StatementEnd
CREATE INDEX IF NOT EXISTS agent_run_sandbox_sessions_account_idx ON agent_run_sandbox_sessions (account_id);

-- +goose Down
DROP TABLE IF EXISTS agent_run_sandbox_sessions;
