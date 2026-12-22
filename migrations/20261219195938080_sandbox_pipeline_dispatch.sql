-- filename: 20261219195938080_sandbox_pipeline_dispatch.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_pipeline_dispatch (
    run_id uuid PRIMARY KEY REFERENCES sandbox_pipeline_plans(run_id) ON DELETE CASCADE,
    branch_key text NOT NULL CHECK (length(branch_key) = 64),
    event_order bigint NOT NULL,
    cancel_in_progress boolean NOT NULL,
    ready_at timestamptz NOT NULL,
    superseded_by uuid
);
CREATE INDEX IF NOT EXISTS sandbox_pipeline_dispatch_order_idx ON sandbox_pipeline_dispatch
    (branch_key, event_order DESC) WHERE superseded_by IS NULL;

CREATE TABLE IF NOT EXISTS sandbox_pipeline_retries (
    event_name text NOT NULL,
    attempt integer NOT NULL CHECK (attempt BETWEEN 1 AND 2),
    run_id uuid NOT NULL REFERENCES sandbox_pipeline_plans(run_id) ON DELETE CASCADE,
    generation integer NOT NULL CHECK (generation >= 0),
    step_name text NOT NULL,
    job_id uuid NOT NULL,
    reason text NOT NULL,
    retry_at timestamptz NOT NULL,
    usage jsonb,
    PRIMARY KEY (event_name, attempt)
);
CREATE INDEX IF NOT EXISTS sandbox_pipeline_retries_run_idx ON sandbox_pipeline_retries (run_id, generation, step_name);

-- +goose Down
DROP TABLE IF EXISTS sandbox_pipeline_retries;
DROP TABLE IF EXISTS sandbox_pipeline_dispatch;
