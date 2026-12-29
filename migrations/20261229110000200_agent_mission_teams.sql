-- filename: 20261229110000200_agent_mission_teams.sql
-- migration-compat: expand
-- ADR-20261229103500 §4-§7: missions started from a team.

-- +goose Up
--
--   * agent_mission_teams marks a mission a team started: which version,
--     what it was started with, and the task whose result is the team's.
--   * Tasks: added_by_task is the planner that added a task; needs_plans
--     names planners whose every task must be done first; plan is what a
--     planner may add; reviews, approve, max_rounds and round belong to a
--     task that checks another. A round above max_rounds waits for a person.
--   * Workers: agent_version keeps the version a team started with, and
--     assigned_only takes only tasks assigned to the worker.
--   * agent_mission_team_notices tells people, once per cause, that a team
--     waits for them.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS agent_mission_teams (
    mission_id uuid PRIMARY KEY REFERENCES agent_missions(id) ON DELETE CASCADE,
    account_id uuid NOT NULL,
    app_id uuid NOT NULL,
    app text NOT NULL,
    name text NOT NULL,
    version integer NOT NULL CHECK (version >= 1),
    result_task integer NOT NULL CHECK (result_task BETWEEN 1 AND 4096),
    inputs jsonb CHECK (inputs IS NULL OR jsonb_typeof(inputs) = 'object'),
    idempotency_key text CHECK (idempotency_key IS NULL OR char_length(idempotency_key) BETWEEN 1 AND 255),
    created_at timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_mission_teams_idempotency_key ON agent_mission_teams (app_id, name, idempotency_key) WHERE idempotency_key IS NOT NULL;

CREATE TABLE IF NOT EXISTS agent_mission_team_notices (
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    -- The task message the team waits because of.
    seq bigint NOT NULL,
    reason text NOT NULL CHECK (reason IN ('question', 'stopped', 'stuck')),
    number integer NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'sent', 'skipped', 'failed')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 10),
    available_at timestamptz NOT NULL,
    lease_until timestamptz,
    channels_notified_at timestamptz,
    last_error text CHECK (last_error IS NULL OR char_length(last_error) <= 256),
    review_url text NOT NULL CHECK (char_length(review_url) BETWEEN 1 AND 2048),
    created_at timestamptz NOT NULL,
    finished_at timestamptz,
    PRIMARY KEY (mission_id, seq),
    CHECK ((state = 'pending') = (finished_at IS NULL))
);
CREATE INDEX IF NOT EXISTS agent_mission_team_notices_due_idx ON agent_mission_team_notices (available_at) WHERE state = 'pending';

ALTER TABLE agent_mission_tasks
    ADD COLUMN IF NOT EXISTS added_by_task integer,
    ADD COLUMN IF NOT EXISTS needs_plans integer[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS plan jsonb,
    ADD COLUMN IF NOT EXISTS reviews integer,
    ADD COLUMN IF NOT EXISTS approve jsonb,
    ADD COLUMN IF NOT EXISTS max_rounds integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS round integer NOT NULL DEFAULT 0;

ALTER TABLE agent_mission_workers
    ADD COLUMN IF NOT EXISTS agent_version integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS assigned_only boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_mission_workers DROP COLUMN IF EXISTS assigned_only, DROP COLUMN IF EXISTS agent_version;
ALTER TABLE agent_mission_tasks DROP COLUMN IF EXISTS round, DROP COLUMN IF EXISTS max_rounds, DROP COLUMN IF EXISTS approve,
    DROP COLUMN IF EXISTS reviews, DROP COLUMN IF EXISTS plan, DROP COLUMN IF EXISTS needs_plans, DROP COLUMN IF EXISTS added_by_task;
DROP TABLE IF EXISTS agent_mission_team_notices;
DROP TABLE IF EXISTS agent_mission_teams;
