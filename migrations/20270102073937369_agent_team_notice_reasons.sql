-- filename: 20270102073937369_agent_team_notice_reasons.sql
-- migration-compat: expand
-- Drops the CHECK that agent_mission_team_notices_reason_v2_check replaced.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_mission_team_notices DROP CONSTRAINT IF EXISTS agent_mission_team_notices_reason_check;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM agent_mission_team_notices WHERE reason = 'waiting';
ALTER TABLE agent_mission_team_notices ADD CONSTRAINT agent_mission_team_notices_reason_check
    CHECK (reason IN ('question', 'stopped', 'stuck')) NOT VALID;
