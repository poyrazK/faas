-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_restore_drill_schedules (
    source_database_id uuid PRIMARY KEY REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    account_id uuid NOT NULL,
    org_id uuid,
    policy_subject_id uuid NOT NULL,
    schedule_id uuid NOT NULL,
    every_seconds integer NOT NULL CHECK (every_seconds BETWEEN 3600 AND 2592000),
    expect_table text NOT NULL,
    next_due_at timestamptz NOT NULL,
    retry_at timestamptz NOT NULL,
    last_run_id uuid,
    code text NOT NULL DEFAULT '',
    next_action text NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS managed_postgres_restore_drill_schedules_due
    ON managed_postgres_restore_drill_schedules (retry_at, source_database_id);

-- +goose Down
DROP TABLE managed_postgres_restore_drill_schedules;
