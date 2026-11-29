-- migration-compat: expand
-- +goose Up
CREATE TABLE IF NOT EXISTS managed_postgres_migration_rehearsals (
    account_id uuid NOT NULL,
    app_id uuid NOT NULL,
    run_id uuid NOT NULL,
    database_id uuid NOT NULL UNIQUE,
    source_database_id uuid NOT NULL,
    base_sha text NOT NULL,
    head_sha text NOT NULL,
    request_sha256 text NOT NULL,
    plan jsonb,
    status text NOT NULL CHECK (status IN ('queued', 'running', 'passed', 'failed', 'expired')),
    step text NOT NULL,
    code text NOT NULL DEFAULT '',
    sqlstate text NOT NULL DEFAULT '',
    base_smoke jsonb,
    head_smoke jsonb,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    cleanup_after timestamptz NOT NULL,
    cleaned_at timestamptz,
    PRIMARY KEY (app_id, run_id)
);

CREATE UNIQUE INDEX IF NOT EXISTS managed_postgres_migration_rehearsals_active
    ON managed_postgres_migration_rehearsals (account_id) WHERE status IN ('queued', 'running');

CREATE INDEX IF NOT EXISTS managed_postgres_migration_rehearsals_cleanup
    ON managed_postgres_migration_rehearsals (cleanup_after) WHERE cleaned_at IS NULL;

-- +goose Down
DROP TABLE managed_postgres_migration_rehearsals;
