-- filename: 20261219195938040_sandbox_workflow_stages.sql
-- migration-compat: expand
-- An outstanding workflow step survives a scheduler or apid restart. Retain
-- the handoff on workflow deletion until apid cancels any outstanding job.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_workflow_stages (
    event_name text PRIMARY KEY,
    run_id uuid NOT NULL,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL,
    step_name text NOT NULL,
    generation integer NOT NULL CHECK (generation >= 0),
    definition text NOT NULL,
    revision integer NOT NULL CHECK (revision >= 0),
    previous_job_id uuid,
    next_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (run_id, generation, step_name)
);
CREATE INDEX IF NOT EXISTS sandbox_workflow_stages_due_idx ON sandbox_workflow_stages (next_at, event_name);

-- +goose Down
DROP TABLE IF EXISTS sandbox_workflow_stages;
