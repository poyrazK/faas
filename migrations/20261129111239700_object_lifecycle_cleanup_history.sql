-- filename: 20261129111239700_object_lifecycle_cleanup_history.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS object_lifecycle_multipart_releases (
    upload_id uuid PRIMARY KEY REFERENCES object_storage_multipart_uploads(id) ON DELETE CASCADE,
    released_part_bytes bigint NOT NULL CHECK (released_part_bytes >= 0)
);

-- +goose Down
DROP TABLE object_lifecycle_multipart_releases;
