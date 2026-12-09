-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS staged_deployment_check_retries (
    id uuid PRIMARY KEY,
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    run_id text NOT NULL,
    run_attempt bigint NOT NULL CHECK (run_attempt > 0),
    job_id text NOT NULL,
    review jsonb NOT NULL,
    status text NOT NULL CHECK (status IN ('planned', 'outcome_unknown', 'accepted', 'attempt_observed', 'rejected')),
    expires_at timestamptz NOT NULL,
    observed_attempt bigint NOT NULL DEFAULT 0,
    reason text NOT NULL DEFAULT '',
    UNIQUE (deployment_id, run_id, run_attempt, job_id)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE staged_deployment_check_retries;
