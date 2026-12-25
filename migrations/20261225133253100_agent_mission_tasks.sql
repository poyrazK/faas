-- filename: 20261225133253100_agent_mission_tasks.sql
-- migration-compat: expand
-- ADR-20261225073835 slice 1: a mission can start without a hosted root
-- thread, and has numbered tasks that any invited agent or person claims.
-- A rootless mission has no root app or endpoint; started_by names who
-- started it. Task numbers and message sequence numbers are counters on the
-- mission row, taken under its lock.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_missions
    ALTER COLUMN root_app_id DROP NOT NULL,
    ALTER COLUMN root_endpoint DROP NOT NULL,
    ADD COLUMN IF NOT EXISTS started_by uuid,
    ADD COLUMN IF NOT EXISTS started_key uuid,
    ADD COLUMN IF NOT EXISTS started_name text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS tasks integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS task_seq bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS task_posts integer NOT NULL DEFAULT 0;
-- NOT VALID here; 20261225133253300 validates it.
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_missions'::regclass AND conname = 'agent_missions_root_check') THEN
    ALTER TABLE agent_missions ADD CONSTRAINT agent_missions_root_check
        CHECK ((root_app_id IS NULL) = (root_endpoint IS NULL) AND (root_endpoint IS NOT NULL OR started_by IS NOT NULL)) NOT VALID;
  END IF;
END $$;

CREATE TABLE IF NOT EXISTS agent_mission_participants (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9._-]{0,63}$'),
    kind text NOT NULL CHECK (kind IN ('person', 'profile', 'key', 'app', 'agent')),
    -- The person behind a person or profile, or the key's account.
    account_id uuid NOT NULL,
    -- api_keys.runs_principal_id, which survives key rotation.
    key_principal uuid,
    app_id uuid,
    added_by text NOT NULL DEFAULT '' CHECK (char_length(added_by) <= 64),
    joined_at timestamptz NOT NULL,
    removed_at timestamptz,
    CHECK ((kind = 'key') = (key_principal IS NOT NULL)),
    CHECK ((kind = 'app') = (app_id IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_mission_participants_name_key ON agent_mission_participants (mission_id, name) WHERE removed_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS agent_mission_participants_person_key ON agent_mission_participants (mission_id, account_id) WHERE removed_at IS NULL AND kind = 'person';
CREATE UNIQUE INDEX IF NOT EXISTS agent_mission_participants_principal_key ON agent_mission_participants (key_principal, mission_id) WHERE removed_at IS NULL AND kind = 'key';
CREATE UNIQUE INDEX IF NOT EXISTS agent_mission_participants_app_key ON agent_mission_participants (app_id, mission_id) WHERE removed_at IS NULL AND kind = 'app';
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_mission_participants;
DELETE FROM agent_missions WHERE root_endpoint IS NULL;
ALTER TABLE agent_missions
    DROP CONSTRAINT IF EXISTS agent_missions_root_check,
    DROP COLUMN IF EXISTS task_posts,
    DROP COLUMN IF EXISTS task_seq,
    DROP COLUMN IF EXISTS tasks,
    DROP COLUMN IF EXISTS started_name,
    DROP COLUMN IF EXISTS started_key,
    DROP COLUMN IF EXISTS started_by,
    ALTER COLUMN root_endpoint SET NOT NULL,
    ALTER COLUMN root_app_id SET NOT NULL;
-- +goose StatementEnd
