-- filename: 20261218193645428_object_deletion_precondition_failed_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- Step 2 of 3: validate the widened deletion code checks.
ALTER TABLE object_deletions VALIDATE CONSTRAINT object_deletions_last_error_code_v2;
ALTER TABLE object_deletions VALIDATE CONSTRAINT object_deletions_failed_code_v2;

-- +goose Down
SELECT 1;
