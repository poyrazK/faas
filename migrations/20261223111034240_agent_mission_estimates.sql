-- filename: 20261223111034240_agent_mission_estimates.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 5c: the estimated cost of each task an outside A2A
-- agent took, counted against the mission's budget. Handoffs are deleted a
-- day after they end; the estimate stays for the mission's life.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_mission_estimates (
    handoff_id uuid PRIMARY KEY,
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    app text NOT NULL,
    estimate_cents bigint NOT NULL CHECK (estimate_cents >= 1)
);
CREATE INDEX IF NOT EXISTS agent_mission_estimates_mission_idx ON agent_mission_estimates (mission_id);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_mission_estimates;
