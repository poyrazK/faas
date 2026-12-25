-- filename: 20261225133106315_sandbox_job_schedules.sql
-- migration-compat: expand
-- ADR-20261223224611 amendment 3: a trigger may also run its job on a cron
-- schedule. schedule_next_at is the slot that is due next, and schedule_try_at
-- is when a worker may next claim it. Each step is guarded so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE sandbox_job_pull_request_triggers
    ADD COLUMN IF NOT EXISTS schedule_cron text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS schedule_timezone text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS schedule_branch text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS schedule_next_at timestamptz,
    ADD COLUMN IF NOT EXISTS schedule_try_at timestamptz,
    ADD COLUMN IF NOT EXISTS schedule_error text NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_job_pull_request_triggers'::regclass AND conname = 'sandbox_job_pull_request_triggers_schedule_check') THEN
  ALTER TABLE sandbox_job_pull_request_triggers ADD CONSTRAINT sandbox_job_pull_request_triggers_schedule_check
        CHECK ((schedule_cron <> '') = (schedule_timezone <> '') AND (schedule_cron <> '') = (schedule_branch <> '')
            AND (schedule_cron <> '') = (schedule_next_at IS NOT NULL) AND (schedule_cron <> '') = (schedule_try_at IS NOT NULL)) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_job_pull_request_triggers VALIDATE CONSTRAINT sandbox_job_pull_request_triggers_schedule_check;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
ALTER TABLE sandbox_job_pull_request_triggers DROP CONSTRAINT IF EXISTS sandbox_job_pull_request_triggers_schedule_check,
    DROP COLUMN IF EXISTS schedule_error, DROP COLUMN IF EXISTS schedule_try_at, DROP COLUMN IF EXISTS schedule_next_at,
    DROP COLUMN IF EXISTS schedule_branch, DROP COLUMN IF EXISTS schedule_timezone, DROP COLUMN IF EXISTS schedule_cron;
RESET lock_timeout;
