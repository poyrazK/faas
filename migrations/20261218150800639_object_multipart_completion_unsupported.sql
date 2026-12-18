-- filename: 20261218150800639_object_multipart_completion_unsupported.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- A guarded replication repair on a backend without result-verified
-- completion is rejected as completion_unsupported, not precondition_failed,
-- so operators do not look for a destination conflict. Step 1 of 3: add the
-- widened check under a new name; later migrations validate it and drop the
-- old check.
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='object_storage_multipart_uploads'::regclass AND conname='object_multipart_completion_error_v2') THEN
  ALTER TABLE object_storage_multipart_uploads ADD CONSTRAINT object_multipart_completion_error_v2 CHECK (
      completion_error_code IN ('','precondition_failed','conditional_conflict','conditional_not_found','completion_unsupported')
      AND (completion_error_code='' OR (state IN ('aborting','aborted') AND (completion_if_match<>'' OR completion_if_none_match<>'')))
  ) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_storage_multipart_uploads DROP CONSTRAINT IF EXISTS object_multipart_completion_error_v2;
