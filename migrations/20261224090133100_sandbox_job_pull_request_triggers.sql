-- filename: 20261224090133100_sandbox_job_pull_request_triggers.sql
-- migration-compat: expand
-- ADR-20261223224611: which repository's pull requests run a saved sandbox
-- job definition. Older apid replicas ignore this table.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_job_pull_request_triggers (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL,
    repository text NOT NULL CHECK (repository <> ''),
    repository_id bigint NOT NULL CHECK (repository_id > 0),
    installation_id bigint NOT NULL CHECK (installation_id > 0),
    base_branches text[] NOT NULL DEFAULT '{}' CHECK (cardinality(base_branches) <= 16),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, name)
);

-- +goose Down
DROP TABLE IF EXISTS sandbox_job_pull_request_triggers;
