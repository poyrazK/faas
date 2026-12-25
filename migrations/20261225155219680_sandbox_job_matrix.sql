-- filename: 20261225155219680_sandbox_job_matrix.sql
-- migration-compat: contract
-- ADR-20261223224611 amendment 4: a trigger may run its job once for every
-- combination of its matrix values, so a commit has one run per combination.
-- No release has used these tables yet. The wider key is built before the old
-- one is dropped, and each step is guarded so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
ALTER TABLE sandbox_job_pull_request_triggers ADD COLUMN IF NOT EXISTS matrix jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE sandbox_job_pull_request_runs ADD COLUMN IF NOT EXISTS matrix text NOT NULL DEFAULT '';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_job_pull_request_triggers'::regclass AND conname = 'sandbox_job_pull_request_triggers_matrix_check') THEN
  ALTER TABLE sandbox_job_pull_request_triggers ADD CONSTRAINT sandbox_job_pull_request_triggers_matrix_check
        CHECK (jsonb_typeof(matrix) = 'object') NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_job_pull_request_triggers VALIDATE CONSTRAINT sandbox_job_pull_request_triggers_matrix_check;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'sandbox_job_pull_request_runs_variant_key' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX sandbox_job_pull_request_runs_variant_key';
 END IF;
END $$;
-- +goose StatementEnd
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS sandbox_job_pull_request_runs_variant_key
    ON sandbox_job_pull_request_runs (account_id, name, repository_id, event, pull_number, branch, head_sha, matrix);
DROP INDEX CONCURRENTLY IF EXISTS sandbox_job_pull_request_runs_source_key;
RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
SET statement_timeout = 0;
DELETE FROM sandbox_job_pull_request_runs WHERE matrix <> '';
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS sandbox_job_pull_request_runs_source_key
    ON sandbox_job_pull_request_runs (account_id, name, repository_id, event, pull_number, branch, head_sha);
DROP INDEX CONCURRENTLY IF EXISTS sandbox_job_pull_request_runs_variant_key;
ALTER TABLE sandbox_job_pull_request_runs DROP COLUMN IF EXISTS matrix;
ALTER TABLE sandbox_job_pull_request_triggers DROP CONSTRAINT IF EXISTS sandbox_job_pull_request_triggers_matrix_check,
    DROP COLUMN IF EXISTS matrix;
RESET lock_timeout;
RESET statement_timeout;
