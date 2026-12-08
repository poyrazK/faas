-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_upload_completions VALIDATE CONSTRAINT object_upload_recovery_lease_v2;

-- +goose Down
SELECT 1;
