-- filename: 20270102073937269_agent_team_invites_validate.sql
-- migration-compat: expand
-- Validates the CHECK 20270102073932303 added, in a later transaction, so
-- the scan does not hold the ADD's lock.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_mission_team_notices VALIDATE CONSTRAINT agent_mission_team_notices_reason_v2_check;

-- +goose Down
-- Validation leaves nothing to undo.
SELECT 1;
