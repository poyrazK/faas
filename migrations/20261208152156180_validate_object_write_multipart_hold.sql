-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_storage_write_admissions
 VALIDATE CONSTRAINT object_write_multipart_hold_check;

-- +goose Down
-- The earlier migration owns the constraint.
SELECT 1;
