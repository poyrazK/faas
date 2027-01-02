-- filename: 20270102110500100_agent_prompt_fix_second_try.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261227160000 amendment 1: a prompt that did not help gets one second
-- try. A release without it judges both tries together and proposes a draft at
-- most.
ALTER TABLE agent_prompt_fixes ADD COLUMN IF NOT EXISTS retry_run_id uuid;
ALTER TABLE agent_prompt_fixes ADD COLUMN IF NOT EXISTS first_prompt text;
ALTER TABLE agent_prompt_fix_replays ADD COLUMN IF NOT EXISTS attempt integer NOT NULL DEFAULT 1;
COMMENT ON COLUMN agent_prompt_fixes.retry_run_id IS
    'ADR-20261227160000 amendment 1: the explanation run that read how the first prompt''s replays went.';
COMMENT ON COLUMN agent_prompt_fixes.first_prompt IS
    'The prompt that did not help, once prompt is the second one. Model text.';

-- +goose Down
ALTER TABLE agent_prompt_fix_replays DROP COLUMN IF EXISTS attempt;
ALTER TABLE agent_prompt_fixes DROP COLUMN IF EXISTS first_prompt;
ALTER TABLE agent_prompt_fixes DROP COLUMN IF EXISTS retry_run_id;
