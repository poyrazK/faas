-- filename: 20261223111034030_agent_handoff_contracts.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 2b: a handoff can carry an output contract
-- (a result schema and required file names) that completion must meet, and
-- the receiver can decline work with a final 'declined' state, whose reason
-- is stored in result_body. The state checks are replaced by named, wider
-- ones (validated, and the originals dropped, in 20261223111034040); old
-- writers never produce 'declined', so they stay compatible.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_handoffs
    ADD COLUMN IF NOT EXISTS result_schema jsonb,
    ADD COLUMN IF NOT EXISTS required_artifacts text[] NOT NULL DEFAULT '{}';

-- New checks are NOT VALID here (new writes are checked at once);
-- 20261223111034040 validates them and drops the narrower originals.
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_contract_check') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_contract_check
        CHECK ((result_schema IS NULL OR octet_length(result_schema::text) <= 2048) AND cardinality(required_artifacts) <= 4) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_state_v2_check') THEN
    ALTER TABLE agent_handoffs
        ADD CONSTRAINT agent_handoffs_state_v2_check
            CHECK (state IN ('pending','accepted','completed','cancelled','expired','declined')) NOT VALID,
        ADD CONSTRAINT agent_handoffs_finished_v2_check
            CHECK ((state IN ('completed','expired','cancelled','declined')) = (finished_at IS NOT NULL)) NOT VALID,
        ADD CONSTRAINT agent_handoffs_result_v2_check
            CHECK ((state IN ('completed','declined')) = (result_body IS NOT NULL)) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DELETE FROM agent_handoffs WHERE state = 'declined';
ALTER TABLE agent_handoffs
    DROP CONSTRAINT IF EXISTS agent_handoffs_contract_check,
    DROP CONSTRAINT IF EXISTS agent_handoffs_state_v2_check,
    DROP CONSTRAINT IF EXISTS agent_handoffs_finished_v2_check,
    DROP CONSTRAINT IF EXISTS agent_handoffs_result_v2_check,
    DROP COLUMN IF EXISTS result_schema,
    DROP COLUMN IF EXISTS required_artifacts,
    ADD CHECK (state IN ('pending','accepted','completed','cancelled','expired')) NOT VALID,
    ADD CHECK ((state IN ('completed','expired','cancelled')) = (finished_at IS NOT NULL)) NOT VALID,
    ADD CHECK ((state = 'completed') = (result_body IS NOT NULL)) NOT VALID;
-- +goose StatementEnd
