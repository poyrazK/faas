-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS deployment_browser_checks (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    workflow_run_id text NOT NULL,
    run_attempt bigint NOT NULL CHECK (run_attempt > 0),
    outcome text NOT NULL CHECK (outcome IN ('running', 'passed', 'failed')),
    response_observed boolean NOT NULL DEFAULT false,
    first_failure text NOT NULL DEFAULT '',
    token_digest text NOT NULL CHECK (length(token_digest) = 64),
    expires_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE deployment_browser_checks;
