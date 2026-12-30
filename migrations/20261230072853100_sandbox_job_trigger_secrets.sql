-- filename: 20261230072853100_sandbox_job_trigger_secrets.sql
-- migration-compat: expand
-- ADR-20261223224611 amendment 12: a trigger that runs only on pushes and a
-- schedule may give the definition's secrets to its runs.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_job_pull_request_triggers ADD COLUMN IF NOT EXISTS allow_secrets boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_job_pull_request_triggers DROP COLUMN IF EXISTS allow_secrets;
