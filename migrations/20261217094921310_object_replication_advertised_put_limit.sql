-- filename: 20261217094921310_object_replication_advertised_put_limit.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- The advertised signed PUT limit can be below the pilot's preferred cutoff.
-- Keep smaller multipart repairs in the same guarded journals.
ALTER TABLE object_replication_repairs
    DROP CONSTRAINT IF EXISTS object_replication_repair_multipart_shape,
    ADD CONSTRAINT object_replication_repair_multipart_shape CHECK (
        (multipart_size_bytes IS NULL AND multipart_checkpoint IS NULL AND multipart_available_at IS NULL)
        OR (multipart_size_bytes IS NOT NULL AND multipart_size_bytes BETWEEN 1 AND 1073741824
            AND size_bytes=0 AND available_at = 'infinity'::timestamptz AND multipart_available_at IS NOT NULL
            AND (multipart_checkpoint IS NULL OR (
                jsonb_typeof(multipart_checkpoint) = 'object'
                AND (upload_id IS NULL) = (multipart_checkpoint ? 'preparing')
            ))
            AND (upload_id IS NULL OR multipart_checkpoint IS NOT NULL)
        )
    ) NOT VALID;

ALTER TABLE object_replication_repairs
    DROP CONSTRAINT IF EXISTS object_replication_repair_multipart_corruption_shape,
    ADD CONSTRAINT object_replication_repair_multipart_corruption_shape CHECK (
        (multipart_corruption_size_bytes IS NULL AND multipart_corruption_available_at IS NULL
            AND multipart_corruption_checkpoint IS NULL)
        OR (multipart_corruption_size_bytes IS NOT NULL
            AND multipart_corruption_size_bytes BETWEEN 1 AND 1073741824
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

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (
        SELECT 1 FROM object_replication_repairs
        WHERE multipart_size_bytes BETWEEN 1 AND 67108864
           OR multipart_corruption_size_bytes BETWEEN 1 AND 67108864
    ) THEN
        RAISE EXCEPTION 'cannot tighten multipart repair size limits while smaller repairs exist';
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE object_replication_repairs
    DROP CONSTRAINT IF EXISTS object_replication_repair_multipart_shape,
    ADD CONSTRAINT object_replication_repair_multipart_shape CHECK (
        (multipart_size_bytes IS NULL AND multipart_checkpoint IS NULL AND multipart_available_at IS NULL)
        OR (multipart_size_bytes IS NOT NULL AND multipart_size_bytes BETWEEN 67108865 AND 1073741824
            AND size_bytes=0 AND available_at = 'infinity'::timestamptz AND multipart_available_at IS NOT NULL
            AND (multipart_checkpoint IS NULL OR (
                jsonb_typeof(multipart_checkpoint) = 'object'
                AND (upload_id IS NULL) = (multipart_checkpoint ? 'preparing')
            ))
            AND (upload_id IS NULL OR multipart_checkpoint IS NOT NULL)
        )
    ) NOT VALID;

ALTER TABLE object_replication_repairs
    DROP CONSTRAINT IF EXISTS object_replication_repair_multipart_corruption_shape,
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

ALTER TABLE object_replication_repairs VALIDATE CONSTRAINT object_replication_repair_multipart_corruption_shape;
