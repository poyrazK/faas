-- filename: 20261217104427100_agent_run_sandbox_task_calls.sql
-- migration-compat: expand
-- ADR-20261027090016 amendment 4, rollout step 3: an agent run reaches
-- gregale_browse through the capability gateway. apid admits the browse task
-- and links it here to the run and the gateway's call ID, as
-- agent_sandbox_task_calls links a stateless agent's task to its thread. One
-- task per (run, call), so a retried call finds its task. Nothing reads or
-- writes the table until the gateway's tool is switched on.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_run_sandbox_task_calls (
    sandbox_id uuid PRIMARY KEY REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    run_id     uuid NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    call_id    text NOT NULL CHECK (char_length(call_id) BETWEEN 1 AND 512),
    tool       text NOT NULL CHECK (tool IN ('gregale_browse')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (run_id, call_id)
);
COMMENT ON TABLE agent_run_sandbox_task_calls IS
    'ADR-20261027090016 amendment 4 links written by apid: the agent run and gateway tool call a sandbox task answers.';
-- +goose StatementEnd
CREATE INDEX IF NOT EXISTS agent_run_sandbox_task_calls_account_idx ON agent_run_sandbox_task_calls (account_id);

-- +goose Down
DROP TABLE IF EXISTS agent_run_sandbox_task_calls;
