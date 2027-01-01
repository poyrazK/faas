-- migration-compat: expand
-- What a deploy's new SQL migrations can do to the release serving while they
-- run (ADR-20261227090000). apid writes one row per checked deployment.

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS deployment_migration_checks (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    baseline_id uuid REFERENCES deployments(id) ON DELETE SET NULL,
    status text NOT NULL CHECK (status IN ('clear', 'risky', 'first_release', 'no_baseline', 'no_migrations', 'unavailable')),
    policy text NOT NULL CHECK (policy IN ('warn', 'block')),
    accepted boolean NOT NULL DEFAULT false,
    -- One shortened SHA-256 per migration of the source; the next release's
    -- new migrations are the ones not listed.
    file_hashes text[] NOT NULL DEFAULT '{}' CHECK (cardinality(file_hashes) <= 2000),
    -- New and unread files and risks: names and places, never SQL.
    findings jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(findings) = 'object' AND pg_column_size(findings) <= 262144),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (status <> 'risky' OR findings ? 'risks')
);

CREATE INDEX IF NOT EXISTS deployment_migration_checks_baseline_idx ON deployment_migration_checks (baseline_id) WHERE baseline_id IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS deployment_migration_checks;
