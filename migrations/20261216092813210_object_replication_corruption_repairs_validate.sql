-- filename: 20261216092813210_object_replication_corruption_repairs_validate.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_repairs VALIDATE CONSTRAINT object_replication_repair_corruption_shape;
ALTER TABLE object_replication_repairs VALIDATE CONSTRAINT object_replication_repair_scrub_finding_fkey;

-- +goose Down
SELECT 1;
