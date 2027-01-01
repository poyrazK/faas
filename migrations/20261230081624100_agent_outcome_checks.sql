-- filename: 20261230081624100_agent_outcome_checks.sql
-- migration-compat: expand
-- ADR-20261225110748 step 2: outcome checks. A version may declare checks, a
-- run waits in verifying while its required checks run, and each check is one
-- row. The columns are nullable and rewrite nothing; the wider state CHECK is
-- validated before the one it replaces is dropped.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS outcome_checks jsonb;
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS outcome_checks_skip text;
COMMENT ON COLUMN agent_runs.outcome_checks_skip IS
    'ADR-20261225110748: why the run skips its version''s outcome checks, decided when it is admitted; NULL runs them.';
-- +goose StatementBegin
DO $do$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_versions'::regclass AND conname = 'agent_versions_outcome_checks_check') THEN
    ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_outcome_checks_check CHECK (
      outcome_checks IS NULL OR (jsonb_typeof(outcome_checks) = 'array' AND jsonb_array_length(outcome_checks) <= 20)) NOT VALID;
  END IF;
END
$do$;
-- +goose StatementEnd
ALTER TABLE agent_versions VALIDATE CONSTRAINT agent_versions_outcome_checks_check;
-- +goose StatementBegin
DO $do$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_runs'::regclass AND conname = 'agent_runs_outcome_checks_skip_check') THEN
    ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_outcome_checks_skip_check CHECK (outcome_checks_skip IS NULL
      OR outcome_checks_skip IN ('dev_run', 'release_test', 'conversation', 'comment_request', 'not_released')) NOT VALID;
  END IF;
END
$do$;
-- +goose StatementEnd
ALTER TABLE agent_runs VALIDATE CONSTRAINT agent_runs_outcome_checks_skip_check;
-- +goose StatementBegin
DO $do$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_runs'::regclass AND conname = 'agent_runs_state_v2_check') THEN
    ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_state_v2_check CHECK (state IN ('queued', 'starting', 'running', 'verifying',
      'delivering', 'succeeded', 'failed', 'timed_out', 'out_of_memory', 'cancelled')) NOT VALID;
  END IF;
END
$do$;
-- +goose StatementEnd
ALTER TABLE agent_runs VALIDATE CONSTRAINT agent_runs_state_v2_check;
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_state_check;

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_run_outcome_checks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    run_id uuid NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    ordinal smallint NOT NULL CHECK (ordinal BETWEEN 0 AND 19),
    name text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    kind text NOT NULL CHECK (kind IN ('sql')),
    advisory boolean NOT NULL DEFAULT false,
    app_id uuid,
    target text NOT NULL DEFAULT '' CHECK (char_length(target) <= 512),
    params jsonb CHECK (params IS NULL OR jsonb_typeof(params) = 'array'),
    state text NOT NULL CHECK (state IN ('pending', 'passed', 'failed', 'unavailable', 'skipped', 'cancelled')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    deadline_at timestamptz NOT NULL,
    give_up_at timestamptz NOT NULL,
    lease_token text CHECK (lease_token IS NULL OR char_length(lease_token) BETWEEN 1 AND 128),
    lease_expires_at timestamptz,
    code text CHECK (code IS NULL OR code ~ '^[a-z][a-z0-9_]{0,63}$'),
    message text CHECK (message IS NULL OR char_length(message) <= 2048),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    CONSTRAINT agent_run_outcome_checks_run_ordinal_key UNIQUE (run_id, ordinal),
    CONSTRAINT agent_run_outcome_checks_finished_check CHECK ((state = 'pending') = (finished_at IS NULL)),
    CONSTRAINT agent_run_outcome_checks_lease_check CHECK ((lease_token IS NULL) = (lease_expires_at IS NULL)
        AND (lease_token IS NULL OR state = 'pending')),
    CONSTRAINT agent_run_outcome_checks_params_open_check CHECK (params IS NULL OR state = 'pending'),
    CONSTRAINT agent_run_outcome_checks_window_check CHECK (give_up_at >= deadline_at)
);
-- +goose StatementEnd
COMMENT ON TABLE agent_run_outcome_checks IS
    'ADR-20261225110748 the outcome checks of agent runs: agentd inserts a finished run''s checks and moves the run, apid runs due checks under a lease and writes only their verdict.';
COMMENT ON COLUMN agent_run_outcome_checks.params IS
    'ADR-20261225110748: the run''s values bound to the check''s statement; dropped when the check ends.';
CREATE INDEX IF NOT EXISTS agent_run_outcome_checks_due_idx ON agent_run_outcome_checks (next_attempt_at) WHERE state = 'pending';
RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
-- Forward-only: keep recorded checks.
SELECT 1;
