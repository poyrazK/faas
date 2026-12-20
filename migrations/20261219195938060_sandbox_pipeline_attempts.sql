-- filename: 20261219195938060_sandbox_pipeline_attempts.sql
-- migration-compat: expand
-- Keep the compact charge after a job receipt expires, until its run is deleted.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_pipeline_attempts (
    run_id uuid NOT NULL REFERENCES sandbox_pipeline_plans(run_id) ON DELETE CASCADE,
    generation integer NOT NULL CHECK (generation >= 0),
    step_name text NOT NULL,
    job_id uuid NOT NULL UNIQUE,
    usage jsonb,
    PRIMARY KEY (run_id, generation, step_name)
);

-- +goose Down
DROP TABLE IF EXISTS sandbox_pipeline_attempts;
