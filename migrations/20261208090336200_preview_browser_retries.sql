-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS preview_browser_retries (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    root_app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    run_id text NOT NULL,
    attempt bigint NOT NULL CHECK (attempt > 0),
    selection_sha text NOT NULL,
    installation_id bigint NOT NULL,
    review jsonb NOT NULL,
    status text NOT NULL CHECK (status IN ('planned', 'outcome_unknown', 'accepted', 'attempt_observed', 'rejected')),
    expires_at timestamptz NOT NULL,
    UNIQUE (root_app_id, run_id, attempt)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE preview_browser_retries;
