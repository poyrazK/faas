-- filename: 20261218232751200_agent_handoff_contracts_validate.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 2b: validates the checks 20261218232751100 added
-- NOT VALID, then drops the original unnamed state, finished and result
-- checks they widen. Each step is its own transaction, so validation scans
-- under a lock that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_contract_check;

ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_state_v2_check;

ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_finished_v2_check;

ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_result_v2_check;

-- The originals were declared inline without names; these are the names
-- Postgres gave them in 20261217122042040.
ALTER TABLE agent_handoffs DROP CONSTRAINT IF EXISTS agent_handoffs_state_check;

ALTER TABLE agent_handoffs DROP CONSTRAINT IF EXISTS agent_handoffs_check2;

ALTER TABLE agent_handoffs DROP CONSTRAINT IF EXISTS agent_handoffs_check3;

-- Fail loudly if a narrow check survived under another name: it would
-- refuse every declined handoff.
-- +goose StatementBegin
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND contype = 'c'
             AND conname NOT LIKE '%v2_check' AND (pg_get_constraintdef(oid) LIKE '%''expired''%'
               OR pg_get_constraintdef(oid) LIKE '%result_body IS NOT NULL%')) THEN
    RAISE EXCEPTION 'agent_handoffs still has a state check without declined';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SELECT 1;
