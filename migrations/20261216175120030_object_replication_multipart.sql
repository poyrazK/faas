-- filename: 20261216175120030_object_replication_multipart.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_work ADD COLUMN IF NOT EXISTS multipart_checkpoint jsonb;
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid='object_replication_work'::regclass
          AND conname='object_replication_multipart_checkpoint_shape'
    ) THEN
        ALTER TABLE object_replication_work ADD CONSTRAINT object_replication_multipart_checkpoint_shape CHECK (
            multipart_checkpoint IS NULL OR (
                jsonb_typeof(multipart_checkpoint) = 'object' AND
                ((upload_id IS NULL) = (multipart_checkpoint ? 'preparing'))
            )
        );
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM object_replication_work WHERE multipart_checkpoint IS NOT NULL) THEN
        RAISE EXCEPTION 'cannot discard replication multipart checkpoints';
    END IF;
END $$;
ALTER TABLE object_replication_work DROP CONSTRAINT object_replication_multipart_checkpoint_shape;
ALTER TABLE object_replication_work DROP COLUMN multipart_checkpoint;
-- +goose StatementEnd
