-- filename: 20270102073932303_agent_team_invites.sql
-- migration-compat: expand
-- ADR-20261229103500 §2: who fills the outside roles of an app's teams.

-- +goose Up
--
--   * agent_team_invites holds who a person invited for a role: an API key,
--     by its identity across rotation, or a person's own login. It stands for
--     every later mission of the team until it is removed.
--   * agent_mission_team_notices may say that a task for an outside agent has
--     waited too long.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS agent_team_invites (
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    team text NOT NULL CHECK (team ~ '^[a-z][a-z0-9-]{0,62}$'),
    role text NOT NULL CHECK (role ~ '^[a-z]([a-z0-9-]{0,58}[a-z0-9])?$'),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    key_principal uuid,
    invited_by uuid NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (app_id, team, role)
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_team_invites_key ON agent_team_invites (app_id, team, key_principal) WHERE key_principal IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_team_invites_account_idx ON agent_team_invites (account_id);

ALTER TABLE agent_mission_team_notices DROP CONSTRAINT IF EXISTS agent_mission_team_notices_reason_check;
ALTER TABLE agent_mission_team_notices ADD CONSTRAINT agent_mission_team_notices_reason_check
    CHECK (reason IN ('question', 'stopped', 'stuck', 'waiting')) NOT VALID;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM agent_mission_team_notices WHERE reason = 'waiting';
ALTER TABLE agent_mission_team_notices DROP CONSTRAINT IF EXISTS agent_mission_team_notices_reason_check;
ALTER TABLE agent_mission_team_notices ADD CONSTRAINT agent_mission_team_notices_reason_check
    CHECK (reason IN ('question', 'stopped', 'stuck')) NOT VALID;
DROP TABLE IF EXISTS agent_team_invites;
