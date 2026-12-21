-- filename: 20261222090000100_agent_a2a_missions.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 5d: A2A tasks in missions.
-- * agent_missions.a2a_consumer_id/a2a_context_id: an inbound mission,
--   started by the receiving account for one caller's A2A context. Its
--   root is nominal (root_thread 'a2a-<id>'); no agent controls it.
-- * agent_handoffs.a2a_depth/a2a_ancestors: the chain a Gregale caller's
--   signed extension carried (depth of the receiving thread, keyed hashes
--   of the apps above it), kept so the receiving thread's own outbound
--   tasks pass it on even outside a mission.
-- * agent_listings.mission_budget_cents: the budget of inbound missions.
-- Checks and the open-context index are validated/built in
-- 20261222090000200.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_missions
    ADD COLUMN IF NOT EXISTS a2a_consumer_id uuid,
    ADD COLUMN IF NOT EXISTS a2a_context_id text NOT NULL DEFAULT '';
ALTER TABLE agent_handoffs
    ADD COLUMN IF NOT EXISTS a2a_depth integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS a2a_ancestors uuid[] NOT NULL DEFAULT '{}';
ALTER TABLE agent_listings
    ADD COLUMN IF NOT EXISTS mission_budget_cents bigint NOT NULL DEFAULT 1000;
-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_missions'::regclass AND conname = 'agent_missions_a2a_check') THEN
    ALTER TABLE agent_missions ADD CONSTRAINT agent_missions_a2a_check CHECK (
      (a2a_consumer_id IS NULL AND a2a_context_id = '')
      OR (a2a_consumer_id IS NOT NULL AND char_length(a2a_context_id) BETWEEN 1 AND 128 AND starts_with(root_thread, 'a2a-'))) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_a2a_chain_check') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_a2a_chain_check CHECK (
      a2a_depth BETWEEN 0 AND 8 AND cardinality(a2a_ancestors) = a2a_depth
      AND (a2a_depth = 0 OR a2a_consumer_id IS NOT NULL)) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_listings'::regclass AND conname = 'agent_listings_mission_budget_check') THEN
    ALTER TABLE agent_listings ADD CONSTRAINT agent_listings_mission_budget_check
      CHECK (mission_budget_cents BETWEEN 1 AND 100000) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_listings DROP CONSTRAINT IF EXISTS agent_listings_mission_budget_check, DROP COLUMN IF EXISTS mission_budget_cents;
ALTER TABLE agent_handoffs DROP CONSTRAINT IF EXISTS agent_handoffs_a2a_chain_check,
    DROP COLUMN IF EXISTS a2a_ancestors, DROP COLUMN IF EXISTS a2a_depth;
ALTER TABLE agent_missions DROP CONSTRAINT IF EXISTS agent_missions_a2a_check,
    DROP COLUMN IF EXISTS a2a_context_id, DROP COLUMN IF EXISTS a2a_consumer_id;
