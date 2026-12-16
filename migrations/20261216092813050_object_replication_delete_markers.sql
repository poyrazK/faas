-- filename: 20261216092813050_object_replication_delete_markers.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_replication_policies ADD COLUMN IF NOT EXISTS replicate_delete_markers boolean NOT NULL DEFAULT false;
ALTER TABLE object_replication_work ADD COLUMN IF NOT EXISTS delete_receipt_id uuid;

-- A marker has no ETag. Keeping it NULL also makes older operators fail
-- closed when they try to scan marker work or a marker head as a live object.
ALTER TABLE object_replication_work ALTER COLUMN source_etag DROP NOT NULL;
ALTER TABLE object_replication_heads ALTER COLUMN target_etag DROP NOT NULL;

DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='object_replication_work'::regclass
        AND conname='object_replication_delete_marker_shape') THEN
        ALTER TABLE object_replication_work ADD CONSTRAINT object_replication_delete_marker_shape CHECK (
            (delete_receipt_id IS NULL OR source_etag IS NULL)
            AND (source_etag IS NOT NULL OR (size_bytes=0 AND upload_id IS NULL AND multipart_checkpoint IS NULL
                AND (state<>'completed' OR delete_receipt_id IS NOT NULL)))
        ) NOT VALID;
    END IF;
END $$;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM object_replication_policies WHERE replicate_delete_markers)
        OR EXISTS (SELECT 1 FROM object_replication_work WHERE source_etag IS NULL)
        OR EXISTS (SELECT 1 FROM object_replication_heads WHERE target_etag IS NULL) THEN
        RAISE EXCEPTION 'cannot discard replication marker work or policies';
    END IF;
END $$;
ALTER TABLE object_replication_work DROP CONSTRAINT object_replication_delete_marker_shape;
ALTER TABLE object_replication_work ALTER COLUMN source_etag SET NOT NULL;
ALTER TABLE object_replication_heads ALTER COLUMN target_etag SET NOT NULL;
ALTER TABLE object_replication_work DROP COLUMN delete_receipt_id;
ALTER TABLE object_replication_policies DROP COLUMN replicate_delete_markers;
-- +goose StatementEnd
