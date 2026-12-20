-- filename: 20261219170000200_agent_paid_handoffs_validate.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3c: validates the price and agent_tasks checks
-- and builds the open paid handoff index without blocking writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_price_check;

ALTER TABLE api_consumer_usage_statements VALIDATE CONSTRAINT api_consumer_usage_statements_agent_tasks_check;

-- A failed concurrent build leaves an invalid index that IF NOT EXISTS
-- would keep; drop it so a rerun builds it again.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'agent_handoffs_priced_open_idx' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX agent_handoffs_priced_open_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_handoffs_priced_open_idx ON agent_handoffs (allowance_id)
    WHERE price_cents > 0 AND finished_at IS NULL;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_handoffs_priced_open_idx;
