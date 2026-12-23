-- filename: 20261219195938160_sandbox_job_definition_publications.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- The immutable revision supplies its predecessor and rollback source.
-- Older writers leave the publication details unknown during rollout.
CREATE TABLE IF NOT EXISTS sandbox_job_definition_publications (
    account_id uuid NOT NULL,
    name text NOT NULL,
    revision integer NOT NULL,
    method text NOT NULL CHECK (method IN ('save','promotion','rollback')),
    published_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    published_by text NOT NULL CHECK (published_by <> ''),
    protection jsonb NOT NULL CHECK (jsonb_typeof(protection) = 'object'),
    gate jsonb CHECK (gate IS NULL OR (method = 'promotion' AND jsonb_typeof(gate) = 'object' AND gate @> '{"outcome":"passed"}')),
    PRIMARY KEY (account_id, name, revision),
    FOREIGN KEY (account_id, name, revision)
        REFERENCES sandbox_job_definitions (account_id, name, revision) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE IF EXISTS sandbox_job_definition_publications;
