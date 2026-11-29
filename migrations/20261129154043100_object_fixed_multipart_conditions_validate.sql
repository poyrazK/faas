-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_storage_multipart_uploads
    VALIDATE CONSTRAINT object_multipart_completion_conditions_v2;

-- +goose Down
SELECT 1;
