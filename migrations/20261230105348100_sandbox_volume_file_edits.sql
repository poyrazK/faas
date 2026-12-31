-- filename: 20261230105348100_sandbox_volume_file_edits.sql
-- migration-compat: expand
-- ADR-20261228053000 amendment 1: files of a named volume deleted, moved and
-- directories made without a session, in the order they were asked for with
-- the uploads. ADR-20261117190000 amendment 3: the nodes that may write them.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_volume_uploads
    ADD COLUMN IF NOT EXISTS operation text NOT NULL DEFAULT 'upload',
    -- to_path is where a move takes path.
    ADD COLUMN IF NOT EXISTS to_path text NOT NULL DEFAULT '',
    -- recursive: a delete may take a directory with what is in it.
    ADD COLUMN IF NOT EXISTS recursive boolean NOT NULL DEFAULT false,
    -- writer_node_ids are the nodes the claim may be written on: secretd
    -- grants them the account's volumes until claimed_until.
    ADD COLUMN IF NOT EXISTS writer_node_ids text[] NOT NULL DEFAULT '{}';
-- Validated by the next migration.
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_volume_uploads'::regclass AND conname = 'sandbox_volume_uploads_operation_chk') THEN
        ALTER TABLE sandbox_volume_uploads ADD CONSTRAINT sandbox_volume_uploads_operation_chk
            CHECK (operation IN ('upload', 'delete', 'move', 'mkdir')) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_volume_uploads'::regclass AND conname = 'sandbox_volume_uploads_to_path_chk') THEN
        ALTER TABLE sandbox_volume_uploads ADD CONSTRAINT sandbox_volume_uploads_to_path_chk
            CHECK (to_path = '' OR (to_path ~ '^/' AND octet_length(to_path) <= 1024)) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_volume_uploads
    DROP COLUMN IF EXISTS writer_node_ids,
    DROP COLUMN IF EXISTS recursive,
    DROP COLUMN IF EXISTS to_path,
    DROP COLUMN IF EXISTS operation;
