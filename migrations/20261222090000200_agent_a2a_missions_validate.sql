-- filename: 20261222090000200_agent_a2a_missions_validate.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 5d: validates the 20261222090000100 checks and
-- builds the index that finds a caller context's open inbound mission
-- (at most one), without blocking writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE agent_missions VALIDATE CONSTRAINT agent_missions_a2a_check;
ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_a2a_chain_check;
ALTER TABLE agent_listings VALIDATE CONSTRAINT agent_listings_mission_budget_check;

-- A failed concurrent build leaves an invalid index that IF NOT EXISTS
-- would keep; drop it first.
-- +goose StatementBegin
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
             WHERE c.relname = 'agent_missions_a2a_open_context' AND NOT i.indisvalid) THEN
    DROP INDEX agent_missions_a2a_open_context;
  END IF;
END $$;
-- +goose StatementEnd
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS agent_missions_a2a_open_context
    ON agent_missions (root_endpoint, a2a_consumer_id, a2a_context_id)
    WHERE state = 'open' AND a2a_consumer_id IS NOT NULL;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_missions_a2a_open_context;
