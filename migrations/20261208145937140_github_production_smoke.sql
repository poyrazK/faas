-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE github_check_updates
    ADD COLUMN IF NOT EXISTS production_workflow_github_id bigint,
    ADD COLUMN IF NOT EXISTS production_workflow_verification_attempt text,
    ADD COLUMN IF NOT EXISTS production_workflow_repository_id bigint,
    ADD COLUMN IF NOT EXISTS production_workflow_run_id bigint;


CREATE TABLE IF NOT EXISTS github_production_smoke_attempts (
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    run_attempt bigint NOT NULL CHECK (run_attempt > 0),
    job_id bigint NOT NULL CHECK (job_id > 0),
    status text NOT NULL CHECK (status IN ('running', 'passed', 'failed')),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (deployment_id, run_attempt)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE github_production_smoke_attempts;
ALTER TABLE github_check_updates
    DROP COLUMN production_workflow_run_id,
    DROP COLUMN production_workflow_repository_id,
    DROP COLUMN production_workflow_verification_attempt,
    DROP COLUMN production_workflow_github_id;
