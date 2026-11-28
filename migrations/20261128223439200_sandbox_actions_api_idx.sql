-- filename: 20261128223439200_sandbox_actions_api_idx.sql
-- migration-compat: expand
-- ADR-20261128180713 §3: an HTTP API action is recorded once per session
-- and Idempotency-Key. Built concurrently so sandbox_actions writes never
-- wait; the table is small, so no timeout bound.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'sandbox_actions_idempotency_idx' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX sandbox_actions_idempotency_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS sandbox_actions_idempotency_idx
    ON sandbox_actions (session_id, idempotency_key) WHERE idempotency_key IS NOT NULL;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS sandbox_actions_idempotency_idx;
