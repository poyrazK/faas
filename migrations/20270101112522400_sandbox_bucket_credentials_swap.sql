-- migration-compat: expand
-- ADR-20261231182920 §8: the holder check, validated by the migration before
-- this one, says everything this one did and also admits a sandbox session.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_storage_workload_credentials DROP CONSTRAINT IF EXISTS object_storage_workload_credentials_caller_check;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM object_storage_workload_credentials WHERE sandbox_id IS NOT NULL;
ALTER TABLE object_storage_workload_credentials DROP CONSTRAINT IF EXISTS object_storage_workload_credentials_caller_check;
ALTER TABLE object_storage_workload_credentials
    ADD CONSTRAINT object_storage_workload_credentials_caller_check CHECK (
        (caller_app_id IS NOT NULL AND job_run_id IS NULL AND task_index IS NULL AND write_key_prefix IS NULL)
        OR (caller_app_id IS NULL AND job_run_id IS NOT NULL AND task_index IS NOT NULL AND binding_id IS NULL)
    );
