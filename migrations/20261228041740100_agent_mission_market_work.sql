-- filename: 20261228041740100_agent_mission_market_work.sql
-- migration-compat: expand
-- ADR-20261224104108 amendment 1: a paid call to a marketplace service counts
-- against its thread's mission: at its highest price until the call exists,
-- then at what the call reserves or charges.

-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_mission_work'::regclass AND conname = 'agent_mission_work_kinds_check') THEN
    ALTER TABLE agent_mission_work ADD CONSTRAINT agent_mission_work_kinds_check
        CHECK (kind IN ('job','run','task','pipeline','sandbox','market')) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE agent_mission_work VALIDATE CONSTRAINT agent_mission_work_kinds_check;
ALTER TABLE agent_mission_work DROP CONSTRAINT IF EXISTS agent_mission_work_kind_check;
ALTER TABLE agent_mission_work ADD COLUMN IF NOT EXISTS market_call_id uuid;
ALTER TABLE agent_mission_work ADD COLUMN IF NOT EXISTS max_millicents bigint NOT NULL DEFAULT 0;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
ALTER TABLE agent_mission_work DROP COLUMN IF EXISTS max_millicents;
ALTER TABLE agent_mission_work DROP COLUMN IF EXISTS market_call_id;
ALTER TABLE agent_mission_work DROP CONSTRAINT IF EXISTS agent_mission_work_kind_check;
ALTER TABLE agent_mission_work ADD CONSTRAINT agent_mission_work_kind_check
    CHECK (kind IN ('job','run','task','pipeline','sandbox')) NOT VALID;
ALTER TABLE agent_mission_work DROP CONSTRAINT IF EXISTS agent_mission_work_kinds_check;
RESET lock_timeout;
