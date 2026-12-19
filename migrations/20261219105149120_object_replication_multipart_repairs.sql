-- filename: 20261219105149120_object_replication_multipart_repairs.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_replication_repairs
    ADD COLUMN IF NOT EXISTS multipart_checkpoint jsonb,
    ADD COLUMN IF NOT EXISTS multipart_available_at timestamptz,
    ADD COLUMN IF NOT EXISTS multipart_size_bytes bigint;

-- Older workers only claim available_at. Keep multipart jobs on the
-- new schedule while either worker version can be running.
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='object_replication_repairs'::regclass
        AND conname='object_replication_repair_multipart_shape') THEN
        ALTER TABLE object_replication_repairs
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
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS object_replication_multipart_guards (
    upload_id uuid PRIMARY KEY REFERENCES object_storage_multipart_uploads(id) ON DELETE CASCADE,
    verified_lease_token text NOT NULL DEFAULT ''
);

-- Guard registrations follow the native upload journal, including when a
-- repair is superseded. Older completion workers cannot dispatch a guarded
-- upload without the current lease's empty-destination proof.
CREATE OR REPLACE FUNCTION guard_replication_multipart_dispatch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM object_replication_multipart_guards g
        WHERE g.upload_id=NEW.id AND (g.verified_lease_token='' OR g.verified_lease_token IS DISTINCT FROM NEW.lease_token)
    ) THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='replication_multipart_destination_guard',
            MESSAGE='Multipart repair requires destination verification under its completion lease';
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS replication_multipart_destination_guard ON object_storage_multipart_uploads;
CREATE TRIGGER replication_multipart_destination_guard BEFORE UPDATE OF completion_dispatched ON object_storage_multipart_uploads
    FOR EACH ROW WHEN (NEW.completion_dispatched AND NOT OLD.completion_dispatched)
    EXECUTE FUNCTION guard_replication_multipart_dispatch();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM object_replication_repairs WHERE multipart_available_at IS NOT NULL)
        OR EXISTS (SELECT 1 FROM object_replication_multipart_guards) THEN
        RAISE EXCEPTION 'cannot discard multipart repair history or its completion guards';
    END IF;
END $$;
DROP TRIGGER IF EXISTS replication_multipart_destination_guard ON object_storage_multipart_uploads;
DROP FUNCTION IF EXISTS guard_replication_multipart_dispatch();
DROP TABLE IF EXISTS object_replication_multipart_guards;
ALTER TABLE object_replication_repairs
    DROP CONSTRAINT IF EXISTS object_replication_repair_multipart_shape,
    DROP COLUMN IF EXISTS multipart_size_bytes,
    DROP COLUMN IF EXISTS multipart_available_at,
    DROP COLUMN IF EXISTS multipart_checkpoint;
-- +goose StatementEnd
