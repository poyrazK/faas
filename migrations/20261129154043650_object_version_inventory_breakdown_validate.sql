-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_storage_version_inventory_entries
    VALIDATE CONSTRAINT object_version_inventory_kind_check;

ALTER TABLE object_storage_bucket_usage
    VALIDATE CONSTRAINT object_bucket_version_breakdown_check;

-- +goose Down
SELECT 1;
