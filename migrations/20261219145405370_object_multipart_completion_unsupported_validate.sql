-- filename: 20261219145405370_object_multipart_completion_unsupported_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- Step 2 of 3: validate the widened completion code check.
ALTER TABLE object_storage_multipart_uploads VALIDATE CONSTRAINT object_multipart_completion_error_v2;

-- +goose Down
SELECT 1;
