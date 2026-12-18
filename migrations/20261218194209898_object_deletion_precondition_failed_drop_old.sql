-- filename: 20261218194209898_object_deletion_precondition_failed_drop_old.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- Step 3 of 3: the validated _v2 checks replace the narrower originals, which
-- would still reject precondition_failed.
ALTER TABLE object_deletions
    DROP CONSTRAINT IF EXISTS object_deletions_last_error_code_check,
    DROP CONSTRAINT IF EXISTS object_deletions_check2;

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM object_deletions WHERE last_error_code='precondition_failed') THEN
  RAISE EXCEPTION 'Cannot discard precondition_failed deletion receipts';
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE object_deletions
    ADD CONSTRAINT object_deletions_last_error_code_check CHECK(last_error_code IN ('','provider_uncertain','configuration','preparation_failed','preparation_expired','provider_rejected','object_protected')) NOT VALID,
    ADD CONSTRAINT object_deletions_check2 CHECK(state<>'failed' OR last_error_code IN ('preparation_failed','preparation_expired','provider_rejected','object_protected')) NOT VALID;
