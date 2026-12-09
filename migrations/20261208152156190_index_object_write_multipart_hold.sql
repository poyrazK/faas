-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid=to_regclass('object_write_multipart_hold_idx') AND NOT indisvalid) THEN
  DROP INDEX object_write_multipart_hold_idx;
 END IF;
END $$;
-- +goose StatementEnd

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS object_write_multipart_hold_idx
 ON object_storage_write_admissions (multipart_upload_id)
 WHERE multipart_hold_lease <> '';

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS object_write_multipart_hold_idx;
