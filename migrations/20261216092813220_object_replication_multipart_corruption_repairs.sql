-- filename: 20261216092813220_object_replication_multipart_corruption_repairs.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_replication_multipart_guards
    ADD COLUMN IF NOT EXISTS expected_native_version_id text;
ALTER TABLE object_replication_repairs
    ADD COLUMN IF NOT EXISTS multipart_corruption_available_at timestamptz,
    ADD COLUMN IF NOT EXISTS multipart_corruption_size_bytes bigint,
    ADD COLUMN IF NOT EXISTS multipart_corruption_checkpoint jsonb;

-- A multipart corruption repair uses its own schedule and checkpoint so
-- workers that only understand missing repairs or single PUT leave it queued.
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='object_replication_repairs'::regclass
        AND conname='object_replication_repair_multipart_corruption_shape') THEN
        ALTER TABLE object_replication_repairs
            ADD CONSTRAINT object_replication_repair_multipart_corruption_shape CHECK (
                (multipart_corruption_size_bytes IS NULL AND multipart_corruption_available_at IS NULL
                    AND multipart_corruption_checkpoint IS NULL)
                OR (multipart_corruption_size_bytes IS NOT NULL
                    AND multipart_corruption_size_bytes BETWEEN 67108865 AND 1073741824
                    AND scrub_id IS NOT NULL AND size_bytes=0
                    AND corruption_available_at='infinity'::timestamptz
                    AND multipart_corruption_available_at IS NOT NULL
                    AND (multipart_corruption_checkpoint IS NULL OR (
                        jsonb_typeof(multipart_corruption_checkpoint)='object'
                        AND (upload_id IS NULL) = (multipart_corruption_checkpoint ? 'preparing')
                    ))
                    AND (upload_id IS NULL OR multipart_corruption_checkpoint IS NOT NULL)
                )
            ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM object_replication_repairs WHERE multipart_corruption_size_bytes IS NOT NULL)
        OR EXISTS (SELECT 1 FROM object_replication_multipart_guards WHERE expected_native_version_id IS NOT NULL) THEN
        RAISE EXCEPTION 'cannot discard multipart corruption repair history or its completion guards';
    END IF;
END $$;
ALTER TABLE object_replication_repairs
    DROP CONSTRAINT object_replication_repair_multipart_corruption_shape,
    DROP COLUMN multipart_corruption_available_at,
    DROP COLUMN multipart_corruption_size_bytes,
    DROP COLUMN multipart_corruption_checkpoint;
ALTER TABLE object_replication_multipart_guards DROP COLUMN expected_native_version_id;
-- +goose StatementEnd
