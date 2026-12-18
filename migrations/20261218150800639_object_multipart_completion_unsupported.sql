-- filename: 20261218150800639_object_multipart_completion_unsupported.sql

-- A guarded replication repair on a backend without result-verified
-- completion is rejected as completion_unsupported, not precondition_failed,
-- so operators do not look for a destination conflict. Widening only.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE object_storage_multipart_uploads DROP CONSTRAINT IF EXISTS object_multipart_completion_error;
ALTER TABLE object_storage_multipart_uploads ADD CONSTRAINT object_multipart_completion_error CHECK (
    completion_error_code IN ('','precondition_failed','conditional_conflict','conditional_not_found','completion_unsupported')
    AND (completion_error_code='' OR (state IN ('aborting','aborted') AND (completion_if_match<>'' OR completion_if_none_match<>'')))
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM object_storage_multipart_uploads WHERE completion_error_code='completion_unsupported') THEN
  RAISE EXCEPTION 'Cannot discard completion_unsupported multipart rejections';
 END IF;
END $$;
ALTER TABLE object_storage_multipart_uploads DROP CONSTRAINT IF EXISTS object_multipart_completion_error;
ALTER TABLE object_storage_multipart_uploads ADD CONSTRAINT object_multipart_completion_error CHECK (
    completion_error_code IN ('','precondition_failed','conditional_conflict','conditional_not_found')
    AND (completion_error_code='' OR (state IN ('aborting','aborted') AND (completion_if_match<>'' OR completion_if_none_match<>'')))
);
-- +goose StatementEnd
