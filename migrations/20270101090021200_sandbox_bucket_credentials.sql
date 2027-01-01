-- filename: 20270101090021200_sandbox_bucket_credentials.sql
-- migration-compat: expand
-- ADR-20261231182920 §3: storage credentials issued to a sandbox session, a
-- third kind of holder besides an app instance and a job task. The next two
-- migrations validate this check, then drop the one that refuses a session.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_storage_workload_credentials ADD COLUMN IF NOT EXISTS sandbox_id uuid;
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'object_storage_workload_credentials'::regclass
                   AND conname = 'object_storage_workload_credentials_holder_check') THEN
        ALTER TABLE object_storage_workload_credentials
            ADD CONSTRAINT object_storage_workload_credentials_holder_check CHECK (
                (caller_app_id IS NOT NULL AND job_run_id IS NULL AND task_index IS NULL AND write_key_prefix IS NULL AND sandbox_id IS NULL)
                OR (caller_app_id IS NULL AND job_run_id IS NOT NULL AND task_index IS NOT NULL AND binding_id IS NULL AND sandbox_id IS NULL)
                OR (caller_app_id IS NULL AND job_run_id IS NULL AND task_index IS NULL AND write_key_prefix IS NULL AND binding_id IS NULL
                    AND sandbox_id IS NOT NULL AND permission = 'read')
            ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM object_storage_workload_credentials WHERE sandbox_id IS NOT NULL;
ALTER TABLE object_storage_workload_credentials DROP CONSTRAINT IF EXISTS object_storage_workload_credentials_holder_check;
ALTER TABLE object_storage_workload_credentials DROP COLUMN IF EXISTS sandbox_id;
