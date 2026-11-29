-- filename: 20261129111239950_object_version_inventory_breakdown.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_storage_version_inventory_entries
    ADD COLUMN inventory_kind text,
    ADD CONSTRAINT object_version_inventory_kind_check
        CHECK (inventory_kind IN ('current', 'retained', 'delete_marker')) NOT VALID;

ALTER TABLE object_storage_bucket_usage
    ADD COLUMN version_breakdown_observed_at timestamptz,
    ADD COLUMN current_version_bytes bigint,
    ADD COLUMN retained_version_bytes bigint,
    ADD COLUMN delete_marker_bytes bigint,
    ADD CONSTRAINT object_bucket_version_breakdown_check CHECK (
        num_nonnulls(version_breakdown_observed_at, current_version_bytes, retained_version_bytes, delete_marker_bytes) = 0
        OR (num_nonnulls(version_breakdown_observed_at, current_version_bytes, retained_version_bytes, delete_marker_bytes) = 4
            AND current_version_bytes >= 0 AND retained_version_bytes >= 0 AND delete_marker_bytes >= 0)
    ) NOT VALID;

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_storage_bucket_usage
    DROP COLUMN delete_marker_bytes,
    DROP COLUMN retained_version_bytes,
    DROP COLUMN current_version_bytes,
    DROP COLUMN version_breakdown_observed_at;

ALTER TABLE object_storage_version_inventory_entries DROP COLUMN inventory_kind;
