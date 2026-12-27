-- filename: 20261227072625576_sandbox_job_trigger_changes.sql
-- migration-compat: expand
-- ADR-20261223224611 amendment 6: a trigger may skip commits that change none of
-- its paths. A run that a person started over ignores them. Each step is
-- guarded so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE sandbox_job_pull_request_triggers ADD COLUMN IF NOT EXISTS changes jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE sandbox_job_pull_request_runs ADD COLUMN IF NOT EXISTS forced boolean NOT NULL DEFAULT false;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_job_pull_request_triggers'::regclass AND conname = 'sandbox_job_pull_request_triggers_changes_check') THEN
  ALTER TABLE sandbox_job_pull_request_triggers ADD CONSTRAINT sandbox_job_pull_request_triggers_changes_check
        CHECK (jsonb_typeof(changes) = 'object') NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_job_pull_request_triggers VALIDATE CONSTRAINT sandbox_job_pull_request_triggers_changes_check;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
ALTER TABLE sandbox_job_pull_request_runs DROP COLUMN IF EXISTS forced;
ALTER TABLE sandbox_job_pull_request_triggers DROP CONSTRAINT IF EXISTS sandbox_job_pull_request_triggers_changes_check,
    DROP COLUMN IF EXISTS changes;
RESET lock_timeout;
