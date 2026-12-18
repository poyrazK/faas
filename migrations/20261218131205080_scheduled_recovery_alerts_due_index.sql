-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- A cancelled concurrent build can leave an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS managed_postgres_recovery_alert_policies_effective_due;
CREATE INDEX CONCURRENTLY managed_postgres_recovery_alert_policies_effective_due
    ON managed_postgres_recovery_alert_policies (LEAST(evaluate_at, scheduled_evaluate_at), source_database_id);

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS managed_postgres_recovery_alert_policies_effective_due;
RESET lock_timeout;
