-- filename: 20261215203801190_object_replication_corruption_repairs.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_replication_repairs
    ALTER COLUMN audit_id DROP NOT NULL,
    ADD COLUMN IF NOT EXISTS scrub_id uuid,
    ADD COLUMN IF NOT EXISTS corruption_sha256 text,
    ADD COLUMN IF NOT EXISTS corruption_target_etag text,
    ADD COLUMN IF NOT EXISTS corruption_available_at timestamptz;

-- Prevent old workers from claiming or rearming an occupied-target repair.
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='object_replication_repairs'::regclass
        AND conname='object_replication_repair_corruption_shape') THEN
        ALTER TABLE object_replication_repairs
            ADD CONSTRAINT object_replication_repair_corruption_shape CHECK (
                (scrub_id IS NULL AND audit_id IS NOT NULL AND corruption_sha256 IS NULL
                    AND corruption_target_etag IS NULL AND corruption_available_at IS NULL)
                OR (scrub_id IS NOT NULL AND audit_id IS NULL AND corruption_sha256 IS NOT NULL
                    AND corruption_sha256 ~ '^[A-Za-z0-9+/]{43}=$'
                    AND corruption_target_etag IS NOT NULL AND octet_length(corruption_target_etag) BETWEEN 3 AND 256
                    AND corruption_available_at IS NOT NULL AND available_at='infinity'::timestamptz
                    AND multipart_size_bytes IS NULL)
            ) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='object_replication_repairs'::regclass
        AND conname='object_replication_repair_scrub_finding_fkey') THEN
        ALTER TABLE object_replication_repairs ADD CONSTRAINT object_replication_repair_scrub_finding_fkey
            FOREIGN KEY (scrub_id,object_key) REFERENCES object_replication_scrub_findings(scrub_id,object_key)
            ON DELETE CASCADE NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM object_replication_repairs WHERE scrub_id IS NOT NULL) THEN
        RAISE EXCEPTION 'cannot discard recorded corruption repairs';
    END IF;
END $$;
ALTER TABLE object_replication_repairs
    DROP CONSTRAINT IF EXISTS object_replication_repair_scrub_finding_fkey,
    DROP CONSTRAINT IF EXISTS object_replication_repair_corruption_shape,
    DROP COLUMN IF EXISTS corruption_available_at,
    DROP COLUMN IF EXISTS corruption_target_etag,
    DROP COLUMN IF EXISTS corruption_sha256,
    DROP COLUMN IF EXISTS scrub_id,
    ALTER COLUMN audit_id SET NOT NULL;
-- +goose StatementEnd
