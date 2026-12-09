-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_migration_traffic_results (
    app_id uuid NOT NULL,
    run_id uuid NOT NULL,
    result jsonb NOT NULL,
    PRIMARY KEY (app_id, run_id),
    CONSTRAINT postgres_migration_traffic_result_run_fk
        FOREIGN KEY (app_id, run_id) REFERENCES managed_postgres_migration_rehearsals (app_id, run_id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE IF EXISTS managed_postgres_migration_traffic_results;
