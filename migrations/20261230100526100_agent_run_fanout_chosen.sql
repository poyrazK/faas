-- filename: 20261230100526100_agent_run_fanout_chosen.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261224162000 amendment 3: the candidate a person chose in place of the
-- winner. winner_run_id stays what the fan-out decided, which statistics read.
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_run_fanouts ADD COLUMN IF NOT EXISTS chosen_run_id uuid;
-- When a person last chose the winner: kept files rank by it.
ALTER TABLE agent_run_fanouts ADD COLUMN IF NOT EXISTS chosen_at timestamptz;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_run_fanouts DROP COLUMN IF EXISTS chosen_at;
ALTER TABLE agent_run_fanouts DROP COLUMN IF EXISTS chosen_run_id;
