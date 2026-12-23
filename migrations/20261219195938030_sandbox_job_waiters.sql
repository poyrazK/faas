-- filename: 20261219195938030_sandbox_job_waiters.sql
-- migration-compat: expand
-- Enable queue admission only after all apid and agentd replicas honor holds.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_job_waiters (
    job_id uuid PRIMARY KEY REFERENCES sandbox_jobs(id) ON DELETE CASCADE,
    sandbox_id uuid NOT NULL UNIQUE REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    group_name text NOT NULL,
    ticket bigint GENERATED ALWAYS AS IDENTITY,
    deadline timestamptz NOT NULL,
    UNIQUE (account_id, group_name, ticket)
);
CREATE INDEX IF NOT EXISTS sandbox_job_waiters_deadline_idx ON sandbox_job_waiters (deadline);

-- +goose Down
DROP TABLE IF EXISTS sandbox_job_waiters;
