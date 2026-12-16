-- filename: 20261216064923070_object_replication_marker_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_work VALIDATE CONSTRAINT object_replication_delete_marker_shape;
ALTER TABLE object_deletions VALIDATE CONSTRAINT object_deletion_expected_current;

-- +goose Down
SELECT 1;
