-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';

CREATE INDEX CONCURRENTLY native_postgres_backup_schedules_verification_pending_idx
    ON native_postgres_backup_schedules (last_success_at, database_id)
    WHERE verification_pending;

RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS native_postgres_backup_schedules_verification_pending_idx;

RESET lock_timeout;
