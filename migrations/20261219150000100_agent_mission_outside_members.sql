-- filename: 20261219150000100_agent_mission_outside_members.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3b: the receiving thread of a handoff to another
-- account joins the mission as an outside member. Outside threads get an
-- opaque reference instead of the mission, their own sub-work is hidden from
-- the owner's timeline, and a handoff can share "members" topics with them.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_mission_threads
    ADD COLUMN IF NOT EXISTS outside boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS member_ref uuid NOT NULL DEFAULT gen_random_uuid();
ALTER TABLE agent_mission_events
    ADD COLUMN IF NOT EXISTS outside boolean NOT NULL DEFAULT false;
ALTER TABLE agent_handoffs ADD COLUMN IF NOT EXISTS share_topics text[] NOT NULL DEFAULT '{}';
-- NOT VALID here; 20261219150000200 validates it.
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_share_topics_check') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_share_topics_check
        CHECK (cardinality(share_topics) <= 8 AND (cardinality(share_topics) = 0 OR listing_id IS NOT NULL)) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_handoffs
    DROP CONSTRAINT IF EXISTS agent_handoffs_share_topics_check,
    DROP COLUMN IF EXISTS share_topics;
ALTER TABLE agent_mission_events DROP COLUMN IF EXISTS outside;
ALTER TABLE agent_mission_threads
    DROP COLUMN IF EXISTS member_ref,
    DROP COLUMN IF EXISTS outside;
-- +goose StatementEnd
