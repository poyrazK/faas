-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_storage_s3_credentials VALIDATE CONSTRAINT object_url_credential_transfer_shape;

-- +goose Down
SELECT 1;
