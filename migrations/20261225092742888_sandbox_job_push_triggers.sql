-- filename: 20261225092742888_sandbox_job_push_triggers.sql
-- migration-compat: contract
-- ADR-20261223224611 amendment 2: triggers also name push branches, and a run
-- belongs to a pull request or to a pushed branch. No release has used these
-- tables yet. The widened checks and key replace the old ones online: added
-- first, then the old ones dropped, each step guarded so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
-- +goose StatementBegin
ALTER TABLE sandbox_job_pull_request_triggers
    ADD COLUMN IF NOT EXISTS push_branches text[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS skip_pull_requests boolean NOT NULL DEFAULT false;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE sandbox_job_pull_request_runs
    ADD COLUMN IF NOT EXISTS event text NOT NULL DEFAULT 'pull_request',
    ADD COLUMN IF NOT EXISTS branch text NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_job_pull_request_triggers'::regclass AND conname = 'sandbox_job_pull_request_triggers_push_branches_check') THEN
  ALTER TABLE sandbox_job_pull_request_triggers ADD CONSTRAINT sandbox_job_pull_request_triggers_push_branches_check
        CHECK (cardinality(push_branches) <= 16) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_job_pull_request_runs'::regclass AND conname = 'sandbox_job_pull_request_runs_event_check') THEN
  ALTER TABLE sandbox_job_pull_request_runs ADD CONSTRAINT sandbox_job_pull_request_runs_event_check
        CHECK (event IN ('pull_request','push','schedule')) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_job_pull_request_runs'::regclass AND conname = 'sandbox_job_pull_request_runs_source_check') THEN
  ALTER TABLE sandbox_job_pull_request_runs ADD CONSTRAINT sandbox_job_pull_request_runs_source_check
        CHECK (CASE WHEN event = 'pull_request' THEN pull_number > 0 AND branch = '' ELSE pull_number = 0 AND branch <> '' END) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_job_pull_request_triggers VALIDATE CONSTRAINT sandbox_job_pull_request_triggers_push_branches_check;
ALTER TABLE sandbox_job_pull_request_runs VALIDATE CONSTRAINT sandbox_job_pull_request_runs_event_check;
ALTER TABLE sandbox_job_pull_request_runs VALIDATE CONSTRAINT sandbox_job_pull_request_runs_source_check;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'sandbox_job_pull_request_runs_source_key' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX sandbox_job_pull_request_runs_source_key';
 END IF;
END $$;
-- +goose StatementEnd
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS sandbox_job_pull_request_runs_source_key
    ON sandbox_job_pull_request_runs (account_id, name, repository_id, event, pull_number, branch, head_sha);
ALTER TABLE sandbox_job_pull_request_runs DROP CONSTRAINT IF EXISTS sandbox_job_pull_request_runs_pull_number_check;
ALTER TABLE sandbox_job_pull_request_runs DROP CONSTRAINT IF EXISTS sandbox_job_pull_request_runs_account_id_name_repository_id_key;
RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
SET statement_timeout = 0;
DELETE FROM sandbox_job_pull_request_runs WHERE event <> 'pull_request';
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS sandbox_job_pull_request_runs_account_id_name_repository_id_key
    ON sandbox_job_pull_request_runs (account_id, name, repository_id, pull_number, head_sha);
DROP INDEX CONCURRENTLY IF EXISTS sandbox_job_pull_request_runs_source_key;
ALTER TABLE sandbox_job_pull_request_runs DROP CONSTRAINT IF EXISTS sandbox_job_pull_request_runs_source_check,
    DROP CONSTRAINT IF EXISTS sandbox_job_pull_request_runs_event_check,
    DROP COLUMN IF EXISTS branch, DROP COLUMN IF EXISTS event;
ALTER TABLE sandbox_job_pull_request_triggers DROP COLUMN IF EXISTS skip_pull_requests, DROP COLUMN IF EXISTS push_branches;
RESET lock_timeout;
RESET statement_timeout;
