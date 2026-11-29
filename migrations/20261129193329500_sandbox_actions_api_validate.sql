-- filename: 20261129193329500_sandbox_actions_api_validate.sql
-- migration-compat: expand
-- ADR-20261128180713 §3: validates the action kind and origin CHECKs added
-- NOT VALID by 20261129193329300, then drops the old kind CHECK, which
-- refuses the new kinds. Each step is its own transaction, so the
-- validations scan under a SHARE UPDATE EXCLUSIVE lock that never blocks
-- writes, and only the drop takes a brief exclusive lock.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_actions VALIDATE CONSTRAINT sandbox_actions_kind_v2_check;

ALTER TABLE sandbox_actions VALIDATE CONSTRAINT sandbox_actions_origin_check;

ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_check;

-- +goose Down
SET lock_timeout = '5s';
-- The old kind CHECK comes back NOT VALID: rows of the new kinds may exist
-- until 20261129193329300's down deletes them.
-- +goose StatementBegin
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot')) NOT VALID;
  END IF;
END
$actions$;
-- +goose StatementEnd
