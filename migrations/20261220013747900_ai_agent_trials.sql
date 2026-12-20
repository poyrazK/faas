-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261218013000. Separate queue so earlier comparison workers cannot
-- consume an agent trial. Only synthetic inputs and redacted results persist.
CREATE TABLE IF NOT EXISTS outbound_ai_agent_trials (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    state text NOT NULL CHECK (state IN ('pending','running','done')),
    plan jsonb NOT NULL,
    report jsonb
);
CREATE INDEX IF NOT EXISTS outbound_ai_agent_trials_queue ON outbound_ai_agent_trials(state,created_at);
CREATE INDEX IF NOT EXISTS outbound_ai_agent_trials_account ON outbound_ai_agent_trials(account_id,created_at);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE outbound_ai_agent_trials;
