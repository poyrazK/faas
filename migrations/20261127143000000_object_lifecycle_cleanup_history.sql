-- filename: 20261127143000000_object_lifecycle_cleanup_history.sql
-- migration-compat: expand
-- +goose Up
CREATE TABLE object_lifecycle_multipart_releases (
    upload_id uuid PRIMARY KEY REFERENCES object_storage_multipart_uploads(id) ON DELETE CASCADE,
    released_part_bytes bigint NOT NULL CHECK (released_part_bytes >= 0)
);

-- +goose Down
DROP TABLE object_lifecycle_multipart_releases;
