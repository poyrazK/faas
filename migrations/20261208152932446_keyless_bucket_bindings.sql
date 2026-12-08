-- filename: 20261208152932446_keyless_bucket_bindings.sql
-- Keyless bucket bindings (ADR-20261208152756): a compute binding whose key is
-- never delivered or resolved, and workload credentials issued from it.
-- migration-compat: expand
-- migration-lint: allow index-build object_storage_workload_credentials: rows live at most 30 minutes and are swept every 5, so the table holds one row per live instance credential (hundreds), and the build is instant

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_storage_s3_credentials
    ADD COLUMN IF NOT EXISTS keyless boolean NOT NULL DEFAULT false;
ALTER TABLE object_storage_workload_credentials
    ADD COLUMN IF NOT EXISTS binding_id uuid REFERENCES object_storage_s3_credentials(id) ON DELETE CASCADE;
CREATE INDEX IF NOT EXISTS object_storage_workload_credentials_binding_idx
    ON object_storage_workload_credentials (binding_id) WHERE binding_id IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP INDEX IF EXISTS object_storage_workload_credentials_binding_idx;
ALTER TABLE object_storage_workload_credentials DROP COLUMN IF EXISTS binding_id;
ALTER TABLE object_storage_s3_credentials DROP COLUMN IF EXISTS keyless;
-- +goose StatementEnd
