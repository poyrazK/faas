-- filename: 20261225183517200_agent_schedule_health.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261225110748 step 1: tell the owner when a scheduled agent stops.
--
-- workflow_schedule_cursors.schedule_since is when the schedule took its
-- current times. Missed times are counted from it, so a new or changed
-- schedule is not late from the start. Rows that exist start now. While the
-- account may not run schedules, schedd moves it along.
--
-- agent_schedule_health remembers, per agent, whether its schedules work, so
-- the account gets one email when they stop and one when they work again.
-- meterd is the only writer. notice is that email: none (nothing to send),
-- pending until due_at, then sent, skipped (no verified address) or failed.
-- notice_subject and notice_body are its text while it is tried, so that every
-- attempt sends the same. workflow_names are the schedules that had a problem
-- since the agent stopped or, once it works again, those that succeeded.
SET LOCAL lock_timeout = '5s';
ALTER TABLE workflow_schedule_cursors ADD COLUMN IF NOT EXISTS schedule_since timestamptz NOT NULL DEFAULT now();
CREATE TABLE IF NOT EXISTS agent_schedule_health (
    agent_id uuid PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    state text NOT NULL CHECK (state IN ('stopped', 'working')),
    workflow_names text[] NOT NULL CHECK (cardinality(workflow_names) > 0),
    changed_at timestamptz NOT NULL,
    stopped_notice_at timestamptz,
    notice text NOT NULL DEFAULT 'none' CHECK (notice IN ('none', 'pending', 'sent', 'skipped', 'failed')),
    due_at timestamptz NOT NULL,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    lease_until timestamptz,
    notice_subject text NOT NULL DEFAULT '',
    notice_body text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS agent_schedule_health_account_idx ON agent_schedule_health (account_id);
COMMENT ON TABLE agent_schedule_health IS 'ADR-20261225110748: whether each agent''s schedules work, and the email about the last change; meterd is the only writer.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_schedule_health;
ALTER TABLE workflow_schedule_cursors DROP COLUMN IF EXISTS schedule_since;
