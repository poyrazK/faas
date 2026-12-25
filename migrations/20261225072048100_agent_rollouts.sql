-- filename: 20261225072048100_agent_rollouts.sql
-- migration-compat: expand

-- +goose Up
-- The foreign key and the new columns lock their tables briefly.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
-- ADR-20261223120000 §11: which version of a managed agent takes its runs.
-- A row is a version that took all runs (completed), or that tries to while
-- from_version still takes the rest (running). The version that takes the
-- runs is the to_version of the newest completed row. schedd and apid write
-- it when they admit a run, and apid when it judges a rollout.
CREATE TABLE IF NOT EXISTS agent_rollouts (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id         uuid NOT NULL,
    agent_id           uuid NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
    from_version       integer,
    to_version         integer NOT NULL,
    state              text NOT NULL,
    reason             text,
    -- What the version's gregale.yaml asked for; NULL when it asked for none.
    share_percent      integer,
    runs_wanted        integer,
    max_spend_increase integer,
    -- Runs admitted since the start, and those of them on to_version.
    runs_admitted      bigint NOT NULL DEFAULT 0,
    runs_new           bigint NOT NULL DEFAULT 0,
    -- The finished runs of both versions when it was decided.
    evidence           jsonb,
    next_check_at      timestamptz NOT NULL DEFAULT now(),
    started_at         timestamptz NOT NULL DEFAULT now(),
    finished_at        timestamptz,
    -- When the email about a version that went back is due; NULL: none is.
    notice_at          timestamptz,
    notice_attempts    integer NOT NULL DEFAULT 0,
    CONSTRAINT agent_rollouts_state_check CHECK (state IN ('running', 'completed', 'reverted', 'superseded')),
    CONSTRAINT agent_rollouts_reason_check CHECK (reason IS NULL OR reason IN ('failures', 'spend', 'person')),
    CONSTRAINT agent_rollouts_from_check CHECK (from_version IS NOT NULL OR state = 'completed'),
    CONSTRAINT agent_rollouts_share_check CHECK (share_percent IS NULL OR share_percent BETWEEN 1 AND 99),
    CONSTRAINT agent_rollouts_settings_check CHECK (state <> 'running' OR (share_percent IS NOT NULL AND runs_wanted > 0)),
    CONSTRAINT agent_rollouts_spend_check CHECK (max_spend_increase IS NULL OR max_spend_increase > 0),
    CONSTRAINT agent_rollouts_counts_check CHECK (runs_new >= 0 AND runs_admitted >= runs_new AND notice_attempts >= 0),
    CONSTRAINT agent_rollouts_finished_check CHECK ((finished_at IS NULL) = (state = 'running'))
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_rollouts_running_idx ON agent_rollouts (agent_id) WHERE state = 'running';
CREATE INDEX IF NOT EXISTS agent_rollouts_agent_idx ON agent_rollouts (agent_id, started_at DESC);
CREATE INDEX IF NOT EXISTS agent_rollouts_due_idx ON agent_rollouts (next_check_at) WHERE state = 'running';
CREATE INDEX IF NOT EXISTS agent_rollouts_notice_idx ON agent_rollouts (notice_at) WHERE notice_at IS NOT NULL;
COMMENT ON TABLE agent_rollouts IS
    'ADR-20261223120000 §11: which version of a managed agent takes its runs, and versions on their way there.';

ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS rollout jsonb;
-- The caller, an offer or another environment chose the run's version, so a
-- rollout does not compare the run.
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS version_fixed boolean NOT NULL DEFAULT false;
-- +goose StatementEnd

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_rollouts TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_runs DROP COLUMN IF EXISTS version_fixed;
ALTER TABLE agent_versions DROP COLUMN IF EXISTS rollout;
DROP TABLE IF EXISTS agent_rollouts;
