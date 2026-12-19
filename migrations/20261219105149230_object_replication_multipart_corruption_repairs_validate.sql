-- filename: 20261219105149230_object_replication_multipart_corruption_repairs_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_repairs VALIDATE CONSTRAINT object_replication_repair_multipart_corruption_shape;

-- +goose Down
SELECT 1;
