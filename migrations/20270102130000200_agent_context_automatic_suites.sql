-- filename: 20270102130000200_agent_context_automatic_suites.sql
-- migration-compat: expand
-- ADR-20261218233807 amendment 18: suites that started by themselves, with
-- their model cost limit (0: none), and whether a proposal was tested.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_context_suites
    ADD COLUMN IF NOT EXISTS automatic boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS max_cost_millicents bigint NOT NULL DEFAULT 0;
ALTER TABLE agent_context_proposals
    ADD COLUMN IF NOT EXISTS tests_state text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS tests_error text NOT NULL DEFAULT '';
COMMENT ON COLUMN agent_context_proposals.tests_state IS 'empty: saved tests were not started; started; skipped, with the reason in tests_error.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_context_proposals
    DROP COLUMN IF EXISTS tests_error,
    DROP COLUMN IF EXISTS tests_state;
ALTER TABLE agent_context_suites
    DROP COLUMN IF EXISTS max_cost_millicents,
    DROP COLUMN IF EXISTS automatic;
