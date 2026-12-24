-- filename: 20261224130000000_sandbox_job_pull_request_runs.sql
-- migration-compat: expand
-- ADR-20261223224611: one run of a saved sandbox job definition per pull
-- request head commit. Older apid replicas ignore this table.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_job_pull_request_runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL,
    repository text NOT NULL CHECK (repository <> ''),
    repository_id bigint NOT NULL CHECK (repository_id > 0),
    installation_id bigint NOT NULL CHECK (installation_id > 0),
    pull_number bigint NOT NULL CHECK (pull_number > 0),
    head_sha text NOT NULL CHECK (head_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
    state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting','running','done')),
    result text CHECK (result IN ('success','failure','timed_out','cancelled','action_required')),
    reason text NOT NULL DEFAULT '',
    stop_reason text NOT NULL DEFAULT '' CHECK (stop_reason IN ('','superseded','pull_request_closed')),
    recheck boolean NOT NULL DEFAULT true,
    generation integer NOT NULL DEFAULT 0 CHECK (generation >= 0),
    infrastructure_retry integer NOT NULL DEFAULT 0 CHECK (infrastructure_retry >= 0),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    revision integer,
    job_id uuid,
    claim uuid,
    next_at timestamptz NOT NULL DEFAULT now(),
    recorded_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, name, repository_id, pull_number, head_sha),
    CHECK ((state = 'done') = (result IS NOT NULL)),
    CHECK (state <> 'running' OR job_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS sandbox_job_pull_request_runs_due_idx ON sandbox_job_pull_request_runs (next_at, id) WHERE state <> 'done';
CREATE INDEX IF NOT EXISTS sandbox_job_pull_request_runs_done_idx ON sandbox_job_pull_request_runs (updated_at) WHERE state = 'done';
CREATE INDEX IF NOT EXISTS sandbox_job_pull_request_triggers_repository_idx ON sandbox_job_pull_request_triggers (account_id, repository_id);

-- +goose Down
DROP INDEX IF EXISTS sandbox_job_pull_request_triggers_repository_idx;
DROP TABLE IF EXISTS sandbox_job_pull_request_runs;
