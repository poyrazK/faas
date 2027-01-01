-- filename: 20261227080357100_sandbox_job_trigger_merge_result.sql
-- migration-compat: expand
-- ADR-20261223224611 amendment 7: a trigger may test a pull request as merged
-- into its base branch.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_job_pull_request_triggers ADD COLUMN IF NOT EXISTS merge_result boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_job_pull_request_triggers DROP COLUMN IF EXISTS merge_result;
