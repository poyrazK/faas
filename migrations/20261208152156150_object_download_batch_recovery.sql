-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS object_download_batch_receipts (
    bucket_id uuid NOT NULL REFERENCES object_buckets(id) ON DELETE CASCADE,
    request_id bytea NOT NULL CHECK (octet_length(request_id) = 32),
    fingerprint bytea NOT NULL CHECK (octet_length(fingerprint) = 32),
    grant_ids uuid[] NOT NULL CHECK (cardinality(grant_ids) BETWEEN 1 AND 16),
    sealed_parts bytea[],
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (bucket_id, request_id),
    CHECK (sealed_parts IS NULL OR cardinality(sealed_parts) = cardinality(grant_ids))
);
CREATE INDEX IF NOT EXISTS object_download_batch_receipts_expiry
    ON object_download_batch_receipts (expires_at);

-- +goose Down
DROP TABLE IF EXISTS object_download_batch_receipts;
