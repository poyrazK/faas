-- filename: 20261218125724111_object_deletion_precondition_failed.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- A guarded deletion whose expected current version does not match fails
-- with its own code, so callers can tell a real precondition mismatch from a
-- generic preparation failure. Step 1 of 3: add the widened checks under new
-- names; a later migration validates them and then drops the old checks.
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='object_deletions'::regclass AND conname='object_deletions_last_error_code_v2') THEN
  ALTER TABLE object_deletions ADD CONSTRAINT object_deletions_last_error_code_v2 CHECK(last_error_code IN ('','provider_uncertain','configuration','preparation_failed','preparation_expired','provider_rejected','object_protected','precondition_failed')) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='object_deletions'::regclass AND conname='object_deletions_failed_code_v2') THEN
  ALTER TABLE object_deletions ADD CONSTRAINT object_deletions_failed_code_v2 CHECK(state<>'failed' OR last_error_code IN ('preparation_failed','preparation_expired','provider_rejected','object_protected','precondition_failed')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_deletions
    DROP CONSTRAINT IF EXISTS object_deletions_failed_code_v2,
    DROP CONSTRAINT IF EXISTS object_deletions_last_error_code_v2;
