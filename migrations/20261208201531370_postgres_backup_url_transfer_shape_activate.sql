-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_storage_s3_credentials DROP CONSTRAINT IF EXISTS object_url_credential_shape;

-- +goose Down
SET LOCAL lock_timeout = '5s';

-- Reapply the old limit to new writes without scanning issued backup credentials.
ALTER TABLE object_storage_s3_credentials ADD CONSTRAINT object_url_credential_shape CHECK (
    (url_request IS NULL AND url_api_key_id IS NULL AND url_expires_at IS NULL AND url_receipt_id IS NULL)
    OR
    (url_request IS NOT NULL AND url_expires_at IS NOT NULL AND url_expires_at > created_at
     AND url_expires_at <= created_at + interval '15 minutes'
     AND managed_app_id IS NULL AND rotation_parent_id IS NULL
     AND ((url_request->>'method' = 'PUT' AND permission = 'write'
           AND (NOT (url_request ? 'multipart') AND url_receipt_id IS NOT NULL
                OR (url_request ? 'multipart') AND url_receipt_id IS NULL))
          OR (url_request->>'method' IN ('GET', 'HEAD') AND permission = 'read' AND url_receipt_id IS NULL)))
) NOT VALID;
