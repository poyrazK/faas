-- filename: 20261230115026300_agent_mission_team_workers.sql
-- migration-compat: expand
-- ADR-20261229103500 §4: agent_version keeps the version a team started its
-- worker with (0 runs the released one), and assigned_only takes only tasks
-- assigned to the worker.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_mission_workers
    ADD COLUMN IF NOT EXISTS agent_version integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS assigned_only boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_mission_workers DROP COLUMN IF EXISTS assigned_only, DROP COLUMN IF EXISTS agent_version;
