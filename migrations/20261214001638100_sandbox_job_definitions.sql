-- filename: 20261214001638100_sandbox_job_definitions.sql
-- migration-compat: expand
-- Immutable source-independent sandbox job plans. Older apid replicas
-- ignore this table. Executions retain the resolved plan in sandbox_jobs.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_job_definitions (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    revision integer NOT NULL CHECK (revision > 0),
    spec jsonb NOT NULL CHECK (jsonb_typeof(spec) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, name, revision)
);

-- +goose Down
DROP TABLE IF EXISTS sandbox_job_definitions;
