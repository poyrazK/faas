-- filename: 20261223111034080_agent_handoff_cross_account_validate.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3a: validates agent_handoffs_cross_account_check
-- and builds the cross-account handoff indexes without blocking writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_cross_account_check;

-- A failed concurrent build leaves an invalid index that IF NOT EXISTS
-- would keep; drop it so a rerun builds it again.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'agent_handoffs_recipient_account_idx' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX agent_handoffs_recipient_account_idx';
 END IF;
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'agent_handoffs_listing_open_idx' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX agent_handoffs_listing_open_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_handoffs_recipient_account_idx ON agent_handoffs (recipient_account_id, created_at)
    WHERE recipient_account_id IS NOT NULL;

CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_handoffs_listing_open_idx ON agent_handoffs (listing_id, account_id)
    WHERE listing_id IS NOT NULL AND finished_at IS NULL;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_handoffs_listing_open_idx;
DROP INDEX CONCURRENTLY IF EXISTS agent_handoffs_recipient_account_idx;
