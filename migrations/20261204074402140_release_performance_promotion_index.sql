-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = '10min';

ALTER TABLE release_performance_snapshots VALIDATE CONSTRAINT release_performance_snapshots_capture_source_v3_check;
ALTER TABLE release_performance_snapshots DROP CONSTRAINT IF EXISTS release_performance_snapshots_capture_source_v2_check;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('release_performance_snapshots_promotion_idx') AND NOT indisvalid) THEN
        DROP INDEX release_performance_snapshots_promotion_idx;
    END IF;
END;
$$;
-- +goose StatementEnd

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS release_performance_snapshots_promotion_idx
    ON release_performance_snapshots (app_id, promotion_id) WHERE promotion_id IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS release_performance_snapshots_promotion_idx;
