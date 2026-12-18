-- migration-compat: expand
-- ADR-20261217133700. Bind hosted approval receipts and decision watches to a callback.
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS hosted_agent_approval_threads (
    approval_id uuid PRIMARY KEY REFERENCES agent_approval_requests(id) ON DELETE CASCADE,
    app_id uuid NOT NULL,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    callback_issued_ns bigint NOT NULL,
    callback_expires_at timestamptz NOT NULL,
    scope_sha256 bytea NOT NULL CHECK (octet_length(scope_sha256) = 32),
    kind text NOT NULL CHECK (kind IN ('job_run', 'workflow_resume')),
    watch_call_id text CHECK (octet_length(watch_call_id) BETWEEN 1 AND 512),
    watch_due_at timestamptz,
    watch_status text CHECK (watch_status IN ('approved', 'denied', 'expired', 'consumed')),
    watch_finished_at timestamptz
);
CREATE INDEX IF NOT EXISTS hosted_agent_approvals_scope_idx ON hosted_agent_approval_threads(scope_sha256, approval_id);
CREATE INDEX IF NOT EXISTS hosted_agent_approvals_watch_idx ON hosted_agent_approval_threads(watch_due_at, approval_id)
    WHERE watch_finished_at IS NULL AND watch_due_at IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE hosted_agent_approval_threads;
