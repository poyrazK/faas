-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'object_storage_s3_credentials'::regclass AND conname = 'object_url_credential_transfer_shape'
    ) THEN
        ALTER TABLE object_storage_s3_credentials ADD CONSTRAINT object_url_credential_transfer_shape CHECK (
            (url_request IS NULL AND url_api_key_id IS NULL AND url_expires_at IS NULL AND url_receipt_id IS NULL)
            OR
            (url_request IS NOT NULL AND url_expires_at IS NOT NULL AND url_expires_at > created_at
             AND (url_expires_at <= created_at + interval '15 minutes'
                  OR (label = 'managed-postgres-backup' AND url_api_key_id IS NULL
                      AND COALESCE(url_request->>'method', '') = 'PUT'
                      AND COALESCE(url_request->>'key', '') LIKE 'postgres-backups/%.dump'
                      AND NOT (url_request ? 'multipart') AND NOT (url_request ? 'job_artifact')
                      AND url_expires_at <= created_at + interval '80 minutes'))
             AND managed_app_id IS NULL AND rotation_parent_id IS NULL
             AND ((url_request->>'method' = 'PUT' AND permission = 'write'
                   AND (NOT (url_request ? 'multipart') AND url_receipt_id IS NOT NULL
                        OR (url_request ? 'multipart') AND url_receipt_id IS NULL))
                  OR (url_request->>'method' IN ('GET', 'HEAD') AND permission = 'read' AND url_receipt_id IS NULL)))
        ) NOT VALID;
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_storage_s3_credentials DROP CONSTRAINT object_url_credential_transfer_shape;
