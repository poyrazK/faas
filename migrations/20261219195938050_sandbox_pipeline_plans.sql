-- filename: 20261219195938050_sandbox_pipeline_plans.sql
-- migration-compat: expand
-- A run keeps its resolved inputs through handoffs and manual resumes.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_pipeline_plans (
    run_id uuid PRIMARY KEY REFERENCES workflow_runs(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    workflow_name text NOT NULL,
    plan jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS sandbox_pipeline_plans_history_idx ON sandbox_pipeline_plans (account_id, app_id, workflow_name, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS sandbox_pipeline_plans;
