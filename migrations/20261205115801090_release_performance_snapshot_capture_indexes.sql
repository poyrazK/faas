-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS release_performance_snapshots_automatic_handoff_idx
    ON release_performance_snapshots (app_id, target_deployment_id)
    WHERE capture_source = 'automatic_handoff';

CREATE INDEX CONCURRENTLY IF NOT EXISTS deployment_first_traffic_full_handoff_idx
    ON deployment_first_traffic (recorded_at, deployment_id)
    WHERE entered_at_full_traffic;

RESET lock_timeout;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS deployment_first_traffic_full_handoff_idx;
DROP INDEX CONCURRENTLY IF EXISTS release_performance_snapshots_automatic_handoff_idx;
