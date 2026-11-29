-- filename: 20261129154043600_object_version_inventory_breakdown.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_storage_version_inventory_entries
    ADD COLUMN IF NOT EXISTS inventory_kind text;

ALTER TABLE object_storage_bucket_usage
    ADD COLUMN IF NOT EXISTS version_breakdown_observed_at timestamptz,
    ADD COLUMN IF NOT EXISTS current_version_bytes bigint,
    ADD COLUMN IF NOT EXISTS retained_version_bytes bigint,
    ADD COLUMN IF NOT EXISTS delete_marker_bytes bigint;

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'object_storage_version_inventory_entries'::regclass
          AND conname = 'object_version_inventory_kind_check'
    ) THEN
        ALTER TABLE object_storage_version_inventory_entries
            ADD CONSTRAINT object_version_inventory_kind_check
                CHECK (inventory_kind IN ('current', 'retained', 'delete_marker')) NOT VALID;
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'object_storage_bucket_usage'::regclass
          AND conname = 'object_bucket_version_breakdown_check'
    ) THEN
        ALTER TABLE object_storage_bucket_usage
            ADD CONSTRAINT object_bucket_version_breakdown_check CHECK (
                num_nonnulls(version_breakdown_observed_at, current_version_bytes, retained_version_bytes, delete_marker_bytes) = 0
                OR (num_nonnulls(version_breakdown_observed_at, current_version_bytes, retained_version_bytes, delete_marker_bytes) = 4
                    AND current_version_bytes >= 0 AND retained_version_bytes >= 0 AND delete_marker_bytes >= 0)
            ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_storage_bucket_usage
    DROP COLUMN delete_marker_bytes,
    DROP COLUMN retained_version_bytes,
    DROP COLUMN current_version_bytes,
    DROP COLUMN version_breakdown_observed_at;

ALTER TABLE object_storage_version_inventory_entries DROP COLUMN inventory_kind;
