-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS staged_deployment_check_grants (
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    run_id bigint NOT NULL CHECK (run_id > 0),
    run_attempt bigint NOT NULL CHECK (run_attempt > 0),
    job_id bigint NOT NULL CHECK (job_id > 0),
    token_digest text NOT NULL,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (deployment_id, run_id, run_attempt)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE staged_deployment_check_grants;
