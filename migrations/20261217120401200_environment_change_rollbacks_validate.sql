-- filename: 20261217120401200_environment_change_rollbacks_validate.sql
-- migration-compat: expand
-- ADR-20261205155648 slice 2: validates the checks 20261217120401100 added
-- NOT VALID, drops environment_changes_kind_check, which refuses a held
-- rollback, and builds the one-pending-rollback index. Each step is its own transaction, so the validation scans under a
-- lock that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE environment_changes VALIDATE CONSTRAINT environment_changes_kind_v2_check;

ALTER TABLE environment_changes VALIDATE CONSTRAINT environment_changes_rollback_check;

ALTER TABLE environment_changes VALIDATE CONSTRAINT environment_changes_request_check;

ALTER TABLE environment_changes DROP CONSTRAINT IF EXISTS environment_changes_kind_check;

-- One pending rollback per app and environment: a newer one supersedes it.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'environment_changes_pending_rollback_uniq' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX environment_changes_pending_rollback_uniq';
 END IF;
END $$;
-- +goose StatementEnd

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS environment_changes_pending_rollback_uniq
    ON environment_changes (app_id, environment_id) WHERE kind = 'rollback' AND state = 'pending';

-- A held request is found by its environment, requester and fingerprint.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'environment_changes_request_idx' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX environment_changes_request_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS environment_changes_request_idx
    ON environment_changes (environment_id, requested_by_account_id, request_fingerprint, created_at DESC)
    WHERE request_fingerprint <> '';

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS environment_changes_request_idx;
DROP INDEX CONCURRENTLY IF EXISTS environment_changes_pending_rollback_uniq;
-- The original comes back NOT VALID: held rollbacks may exist until
-- 20261217120401100's down deletes them.
-- +goose StatementBegin
DO $v1$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'environment_changes'::regclass AND conname = 'environment_changes_kind_check') THEN
    ALTER TABLE environment_changes ADD CONSTRAINT environment_changes_kind_check CHECK (kind IN ('deploy')) NOT VALID;
  END IF;
END
$v1$;
-- +goose StatementEnd
