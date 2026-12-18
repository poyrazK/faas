-- filename: 20261218194214897_object_multipart_completion_unsupported_drop_old.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- Step 3 of 3: the validated _v2 check replaces the narrower original, which
-- would still reject completion_unsupported.
ALTER TABLE object_storage_multipart_uploads DROP CONSTRAINT IF EXISTS object_multipart_completion_error;

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM object_storage_multipart_uploads WHERE completion_error_code='completion_unsupported') THEN
  RAISE EXCEPTION 'Cannot discard completion_unsupported multipart rejections';
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE object_storage_multipart_uploads ADD CONSTRAINT object_multipart_completion_error CHECK (
    completion_error_code IN ('','precondition_failed','conditional_conflict','conditional_not_found')
    AND (completion_error_code='' OR (state IN ('aborting','aborted') AND (completion_if_match<>'' OR completion_if_none_match<>'')))
) NOT VALID;
