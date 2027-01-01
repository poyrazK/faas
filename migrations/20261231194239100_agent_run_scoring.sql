-- filename: 20261231194239100_agent_run_scoring.sql
-- migration-compat: expand
-- ADR-20261222121500 amendment 8: a model grades a sample of an agent's
-- succeeded runs. 20261231194239200 has a gradual rollout compare the grades.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS scoring jsonb;
COMMENT ON COLUMN agent_versions.scoring IS
    'ADR-20261222121500 amendment 8: the model, criteria, sample and monthly budget that grade the version''s runs; null grades none.';

-- One row per run to grade, written with the run's end. outboundd leases a
-- pending one and ends it; apid reads what is left for a rollout.
CREATE TABLE IF NOT EXISTS agent_run_gradings (
    run_id         uuid PRIMARY KEY REFERENCES agent_runs (id) ON DELETE CASCADE,
    account_id     uuid NOT NULL,
    agent_id       uuid NOT NULL,
    -- The version whose scoring grades the run. In a rollout that is the new
    -- version for both sides, so one rubric compares them.
    rubric_version integer NOT NULL,
    state          text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'done', 'skipped', 'failed')),
    reason         text CHECK (reason IS NULL OR char_length(reason) BETWEEN 1 AND 64),
    attempts       integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    claimed_until  timestamptz,
    -- When the run was last taken: accounts take turns by it.
    claimed_at     timestamptz,
    -- After a failed call, when to try again. The account's other runs go on.
    next_attempt_at timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    finished_at    timestamptz,
    CONSTRAINT agent_run_gradings_finished_check CHECK ((finished_at IS NULL) = (state = 'pending')),
    CONSTRAINT agent_run_gradings_why_check CHECK ((reason IS NOT NULL) = (state IN ('skipped', 'failed')))
);
CREATE INDEX IF NOT EXISTS agent_run_gradings_pending_idx ON agent_run_gradings (created_at) WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS agent_run_gradings_agent_idx ON agent_run_gradings (agent_id, rubric_version, created_at DESC);
CREATE INDEX IF NOT EXISTS agent_run_gradings_leased_idx ON agent_run_gradings (account_id) WHERE state = 'pending' AND claimed_until IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_run_gradings_turn_idx ON agent_run_gradings (account_id, claimed_at DESC) WHERE claimed_at IS NOT NULL;
COMMENT ON TABLE agent_run_gradings IS
    'ADR-20261222121500 amendment 8: runs a model grades. The grades are agent_run_scores rows with source auto.';

-- What grading used per agent and UTC day. It outlives the runs, so deleting
-- one frees no part of a limit.
CREATE TABLE IF NOT EXISTS agent_scoring_days (
    agent_id         uuid NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
    day              date NOT NULL,
    account_id       uuid NOT NULL,
    graded           integer NOT NULL DEFAULT 0 CHECK (graded >= 0),
    spent_millicents bigint NOT NULL DEFAULT 0 CHECK (spent_millicents >= 0),
    PRIMARY KEY (agent_id, day)
);
CREATE INDEX IF NOT EXISTS agent_scoring_days_account_idx ON agent_scoring_days (account_id, day);
COMMENT ON TABLE agent_scoring_days IS
    'ADR-20261222121500 amendment 8: runs graded and model spend of an agent''s automatic scoring, per UTC day.';

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_run_gradings, agent_scoring_days TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_scoring_days;
DROP TABLE IF EXISTS agent_run_gradings;
ALTER TABLE agent_versions DROP COLUMN IF EXISTS scoring;
