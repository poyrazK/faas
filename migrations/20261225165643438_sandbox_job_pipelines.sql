-- filename: 20261225165643438_sandbox_job_pipelines.sql
-- migration-compat: contract
-- ADR-20261223224611 amendment 5: a trigger may run a stored workflow of
-- sandbox stages instead of its definition alone. A started run then has a
-- workflow run and no job, so the check that wanted a job is replaced. No
-- release has used these tables yet.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
ALTER TABLE sandbox_job_pull_request_triggers ADD COLUMN IF NOT EXISTS workflow text NOT NULL DEFAULT '';
ALTER TABLE sandbox_job_pull_request_runs ADD COLUMN IF NOT EXISTS workflow text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS workflow_run_id uuid;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_job_pull_request_runs'::regclass AND conname = 'sandbox_job_pull_request_runs_started_check') THEN
  ALTER TABLE sandbox_job_pull_request_runs ADD CONSTRAINT sandbox_job_pull_request_runs_started_check
        CHECK (state <> 'running' OR job_id IS NOT NULL OR workflow_run_id IS NOT NULL) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_job_pull_request_runs VALIDATE CONSTRAINT sandbox_job_pull_request_runs_started_check;
ALTER TABLE sandbox_job_pull_request_runs DROP CONSTRAINT IF EXISTS sandbox_job_pull_request_runs_check1;
RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
SET statement_timeout = 0;
DELETE FROM sandbox_job_pull_request_runs WHERE workflow <> '';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_job_pull_request_runs'::regclass AND conname = 'sandbox_job_pull_request_runs_check1') THEN
  ALTER TABLE sandbox_job_pull_request_runs ADD CONSTRAINT sandbox_job_pull_request_runs_check1
        CHECK (state <> 'running' OR job_id IS NOT NULL) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_job_pull_request_runs VALIDATE CONSTRAINT sandbox_job_pull_request_runs_check1;
ALTER TABLE sandbox_job_pull_request_runs DROP CONSTRAINT IF EXISTS sandbox_job_pull_request_runs_started_check,
    DROP COLUMN IF EXISTS workflow, DROP COLUMN IF EXISTS workflow_run_id;
ALTER TABLE sandbox_job_pull_request_triggers DROP COLUMN IF EXISTS workflow;
RESET lock_timeout;
RESET statement_timeout;
