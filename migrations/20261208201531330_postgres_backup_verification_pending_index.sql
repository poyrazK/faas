-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- A cancelled build can leave an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS native_postgres_backup_schedules_verification_pending_idx;
CREATE INDEX CONCURRENTLY native_postgres_backup_schedules_verification_pending_idx
    ON native_postgres_backup_schedules (last_success_at, database_id)
    WHERE verification_pending;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS native_postgres_backup_schedules_verification_pending_idx;

RESET lock_timeout;
