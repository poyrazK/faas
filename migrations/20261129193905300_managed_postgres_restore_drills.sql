-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_restore_drills (
    source_database_id uuid NOT NULL REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    run_id uuid NOT NULL,
    account_id uuid NOT NULL,
    org_id uuid NOT NULL,
    policy_subject_id uuid NOT NULL,
    target_database_id uuid NOT NULL UNIQUE,
    source_backend_id text NOT NULL,
    source_backend_fingerprint text NOT NULL,
    source_resource_id text NOT NULL,
    point_in_time timestamptz NOT NULL,
    expect_table text NOT NULL,
    status text NOT NULL DEFAULT 'running' CHECK (status IN ('running','passed','failed')),
    step text NOT NULL DEFAULT 'restore' CHECK (step IN ('restore','check','cleanup','complete')),
    code text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    retry_at timestamptz NOT NULL,
    checked_at timestamptz,
    cleaned_at timestamptz,
    lease_token uuid,
    lease_until timestamptz,
    PRIMARY KEY (source_database_id, run_id)
);

CREATE INDEX IF NOT EXISTS managed_postgres_restore_drills_due
    ON managed_postgres_restore_drills (retry_at, source_database_id, run_id)
    WHERE step <> 'complete';

CREATE INDEX IF NOT EXISTS managed_postgres_restore_drills_latest
    ON managed_postgres_restore_drills (source_database_id, checked_at DESC, run_id DESC)
    WHERE status = 'passed';

-- +goose Down
DROP TABLE managed_postgres_restore_drills;
