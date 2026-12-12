-- migration-compat: expand
-- ADR-20261211103408 §5: validate the workload credential caller and job
-- scope checks. Every row an earlier release wrote names an app caller and no
-- job, so it passes both.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_storage_workload_credentials VALIDATE CONSTRAINT object_storage_workload_credentials_caller_check;
ALTER TABLE object_storage_workload_credentials VALIDATE CONSTRAINT object_storage_workload_credentials_job_scope_check;

-- +goose Down
SELECT 1;
