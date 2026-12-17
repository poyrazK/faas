-- filename: 20261217094921311_object_replication_advertised_put_limit_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_repairs VALIDATE CONSTRAINT object_replication_repair_multipart_corruption_shape;

-- +goose Down
SELECT 1;
