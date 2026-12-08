-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS native_postgres_backup_schedule_changes (
    id uuid PRIMARY KEY,
    project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    database_id uuid NOT NULL REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    owner_id text NOT NULL,
    org_id text NOT NULL,
    expires_at timestamptz NOT NULL,
    fingerprint text NOT NULL,
    environment_ids text[] NOT NULL,
    plan jsonb NOT NULL,
    receipt jsonb
);

CREATE INDEX IF NOT EXISTS native_postgres_backup_schedule_changes_database_idx
    ON native_postgres_backup_schedule_changes (database_id);
CREATE INDEX IF NOT EXISTS native_postgres_backup_schedule_changes_project_expiry_idx
    ON native_postgres_backup_schedule_changes (project_id, expires_at);

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE native_postgres_backup_schedule_changes;
