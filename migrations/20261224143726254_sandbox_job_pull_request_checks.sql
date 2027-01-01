-- filename: 20261224143726254_sandbox_job_pull_request_checks.sql
-- migration-compat: expand
-- ADR-20261223224611: githubd's delivery state for the GitHub Check of a
-- sandbox job pull request run. Older githubd replicas ignore this table.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_job_pull_request_checks (
    run_id uuid PRIMARY KEY REFERENCES sandbox_job_pull_request_runs(id) ON DELETE CASCADE,
    check_id bigint CHECK (check_id > 0),
    number integer NOT NULL DEFAULT 1 CHECK (number > 0),
    completed boolean NOT NULL DEFAULT false,
    settled boolean NOT NULL DEFAULT false,
    seen text NOT NULL DEFAULT '',
    delivered text NOT NULL DEFAULT '',
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    claim uuid,
    next_at timestamptz NOT NULL DEFAULT now(),
    CHECK (NOT completed OR check_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS sandbox_job_pull_request_checks_open_idx ON sandbox_job_pull_request_checks (run_id) WHERE NOT settled;

-- +goose Down
DROP TABLE IF EXISTS sandbox_job_pull_request_checks;
