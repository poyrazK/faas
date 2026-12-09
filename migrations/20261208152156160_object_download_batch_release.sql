-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS object_download_batch_releases (
    bucket_id uuid NOT NULL REFERENCES object_buckets(id) ON DELETE CASCADE,
    request_id bytea NOT NULL CHECK (octet_length(request_id) = 32),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (bucket_id, request_id)
);
CREATE INDEX IF NOT EXISTS object_download_batch_releases_expiry
    ON object_download_batch_releases (expires_at);

-- Older API replicas already serialize receipt insertion on the bucket.
-- Reject their late inserts too, rolling back the grants and charges.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION protect_object_download_batch_release() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM object_download_batch_releases
        WHERE bucket_id = NEW.bucket_id AND request_id = NEW.request_id
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', CONSTRAINT = 'object_download_batch_released',
            MESSAGE = 'The download signing batch has been released';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER object_download_batch_release_guard
    BEFORE INSERT ON object_download_batch_receipts
    FOR EACH ROW EXECUTE FUNCTION protect_object_download_batch_release();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS object_download_batch_release_guard ON object_download_batch_receipts;
DROP FUNCTION IF EXISTS protect_object_download_batch_release();
DROP TABLE IF EXISTS object_download_batch_releases;
