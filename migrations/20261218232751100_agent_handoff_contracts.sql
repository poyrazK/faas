-- filename: 20261218232751100_agent_handoff_contracts.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 2b: a handoff can carry an output contract
-- (a result schema and required file names) that completion must meet, and
-- the receiver can decline work with a final 'declined' state, whose reason
-- is stored in result_body. The state checks are replaced by named, wider
-- ones; old writers never produce 'declined', so they stay compatible.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_handoffs
    ADD COLUMN IF NOT EXISTS result_schema jsonb CHECK (result_schema IS NULL OR octet_length(result_schema::text) <= 2048),
    ADD COLUMN IF NOT EXISTS required_artifacts text[] NOT NULL DEFAULT '{}' CHECK (cardinality(required_artifacts) <= 4);

DO $$
DECLARE c record;
BEGIN
    FOR c IN SELECT conname FROM pg_constraint
        WHERE conrelid = 'agent_handoffs'::regclass AND contype = 'c'
        AND (pg_get_constraintdef(oid) LIKE '%''expired''%' OR pg_get_constraintdef(oid) LIKE '%result_body IS NOT NULL%')
    LOOP
        EXECUTE format('ALTER TABLE agent_handoffs DROP CONSTRAINT %I', c.conname);
    END LOOP;
END $$;

ALTER TABLE agent_handoffs
    ADD CONSTRAINT agent_handoffs_state_v2_check
        CHECK (state IN ('pending','accepted','completed','cancelled','expired','declined')),
    ADD CONSTRAINT agent_handoffs_finished_v2_check
        CHECK ((state IN ('completed','expired','cancelled','declined')) = (finished_at IS NOT NULL)),
    ADD CONSTRAINT agent_handoffs_result_v2_check
        CHECK ((state IN ('completed','declined')) = (result_body IS NOT NULL));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM agent_handoffs WHERE state = 'declined';
ALTER TABLE agent_handoffs
    DROP CONSTRAINT IF EXISTS agent_handoffs_state_v2_check,
    DROP CONSTRAINT IF EXISTS agent_handoffs_finished_v2_check,
    DROP CONSTRAINT IF EXISTS agent_handoffs_result_v2_check,
    DROP COLUMN IF EXISTS result_schema,
    DROP COLUMN IF EXISTS required_artifacts,
    ADD CHECK (state IN ('pending','accepted','completed','cancelled','expired')),
    ADD CHECK ((state IN ('completed','expired','cancelled')) = (finished_at IS NOT NULL)),
    ADD CHECK ((state = 'completed') = (result_body IS NOT NULL));
-- +goose StatementEnd
