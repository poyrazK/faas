-- filename: 20261219105149380_object_deletion_precondition_failed_drop_old.sql
-- migration-compat: contract

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- Step 3 of 3: the validated _v2 checks replace the narrower originals, which
-- would still reject precondition_failed, and take over their names so older
-- migrations' Down steps still find the constraints they rewrite.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='object_deletions'::regclass AND conname='object_deletions_last_error_code_v2') THEN
  ALTER TABLE object_deletions DROP CONSTRAINT IF EXISTS object_deletions_last_error_code_check;
  ALTER TABLE object_deletions RENAME CONSTRAINT object_deletions_last_error_code_v2 TO object_deletions_last_error_code_check;
 END IF;
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='object_deletions'::regclass AND conname='object_deletions_failed_code_v2') THEN
  ALTER TABLE object_deletions DROP CONSTRAINT IF EXISTS object_deletions_check2;
  ALTER TABLE object_deletions RENAME CONSTRAINT object_deletions_failed_code_v2 TO object_deletions_check2;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM object_deletions WHERE last_error_code='precondition_failed') THEN
  RAISE EXCEPTION 'Cannot discard precondition_failed deletion receipts';
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE object_deletions RENAME CONSTRAINT object_deletions_last_error_code_check TO object_deletions_last_error_code_v2;
ALTER TABLE object_deletions RENAME CONSTRAINT object_deletions_check2 TO object_deletions_failed_code_v2;
ALTER TABLE object_deletions
    ADD CONSTRAINT object_deletions_last_error_code_check CHECK(last_error_code IN ('','provider_uncertain','configuration','preparation_failed','preparation_expired','provider_rejected','object_protected')) NOT VALID,
    ADD CONSTRAINT object_deletions_check2 CHECK(state<>'failed' OR last_error_code IN ('preparation_failed','preparation_expired','provider_rejected','object_protected')) NOT VALID;
