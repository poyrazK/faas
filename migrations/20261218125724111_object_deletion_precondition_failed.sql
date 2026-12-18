-- filename: 20261218125724111_object_deletion_precondition_failed.sql

-- A guarded deletion whose expected current version does not match fails
-- with its own code, so callers can tell a real precondition mismatch from a
-- generic preparation failure. Widening only: every existing row stays valid.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE object_deletions DROP CONSTRAINT IF EXISTS object_deletions_last_error_code_check;
ALTER TABLE object_deletions ADD CONSTRAINT object_deletions_last_error_code_check CHECK(last_error_code IN ('','provider_uncertain','configuration','preparation_failed','preparation_expired','provider_rejected','object_protected','precondition_failed'));
ALTER TABLE object_deletions DROP CONSTRAINT IF EXISTS object_deletions_check2;
ALTER TABLE object_deletions ADD CONSTRAINT object_deletions_check2 CHECK(state<>'failed' OR last_error_code IN ('preparation_failed','preparation_expired','provider_rejected','object_protected','precondition_failed'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM object_deletions WHERE last_error_code='precondition_failed') THEN
  RAISE EXCEPTION 'Cannot discard precondition_failed deletion receipts';
 END IF;
END $$;
ALTER TABLE object_deletions DROP CONSTRAINT IF EXISTS object_deletions_check2;
ALTER TABLE object_deletions ADD CONSTRAINT object_deletions_check2 CHECK(state<>'failed' OR last_error_code IN ('preparation_failed','preparation_expired','provider_rejected','object_protected'));
ALTER TABLE object_deletions DROP CONSTRAINT IF EXISTS object_deletions_last_error_code_check;
ALTER TABLE object_deletions ADD CONSTRAINT object_deletions_last_error_code_check CHECK(last_error_code IN ('','provider_uncertain','configuration','preparation_failed','preparation_expired','provider_rejected','object_protected'));
-- +goose StatementEnd
