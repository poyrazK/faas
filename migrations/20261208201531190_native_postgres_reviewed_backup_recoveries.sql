-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS native_postgres_reviewed_backup_recoveries (
    plan_id uuid PRIMARY KEY REFERENCES native_postgres_reviewed_backup_first_runs(plan_id) ON DELETE CASCADE,
    database_id uuid NOT NULL,
    operation_id uuid NOT NULL,
    CONSTRAINT reviewed_backup_recoveries_operation_key UNIQUE (database_id, operation_id),
    CONSTRAINT reviewed_backup_recoveries_refresh_fkey FOREIGN KEY (database_id, operation_id) REFERENCES native_postgres_backup_refreshes(database_id, id) ON DELETE CASCADE
);

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE native_postgres_reviewed_backup_recoveries;
