-- filename: 20261224182914200_agent_run_usage_recorded_idx.sql
-- migration-compat: expand
-- ADR-20261214155209 amendment 3: the billing pass reads the last week of
-- agent run usage records by recorded_at. A build that was interrupted
-- leaves an invalid index, so it is dropped first.

-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS agent_run_usage_recorded_idx;
CREATE INDEX CONCURRENTLY agent_run_usage_recorded_idx ON agent_run_usage (recorded_at);

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_run_usage_recorded_idx;
RESET lock_timeout;
