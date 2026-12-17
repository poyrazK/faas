-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- A canceled concurrent build can leave an invalid index before Goose
-- records this migration. Remove only that incomplete build on retry.
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_index
               WHERE indexrelid = to_regclass(format('%I.release_database_switches_recheck_due', current_schema()))
                 AND NOT indisvalid) THEN
        DROP INDEX release_database_switches_recheck_due;
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS release_database_switches_recheck_due
    ON release_database_switches (retry_at, id)
    WHERE phase = 'completed' AND health_status = 'failed'
      AND verification #>> '{current,status}' = 'checking';

-- A canceled concurrent build can leave an invalid index before Goose
-- records this migration. Remove only that incomplete build on retry.
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_index
               WHERE indexrelid = to_regclass(format('%I.deployment_rollback_operations_health_due', current_schema()))
                 AND NOT indisvalid) THEN
        DROP INDEX deployment_rollback_operations_health_due;
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS deployment_rollback_operations_health_due
    ON deployment_rollback_operations (rollback_health_after, id)
    WHERE status = 'complete' AND rollback_health_after IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS release_database_switches_recheck_due;
DROP INDEX CONCURRENTLY IF EXISTS deployment_rollback_operations_health_due;
RESET lock_timeout;
