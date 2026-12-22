-- filename: 20261222180000100_agent_runs_customer_finished_idx.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20261222164500 slice 1: Customer 360 sums each platform tenant's
-- finished agent runs for one month. A cancelled concurrent build can leave
-- an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS agent_runs_customer_finished_idx;
CREATE INDEX CONCURRENTLY agent_runs_customer_finished_idx
    ON agent_runs (account_id, tenant_id, finished_at)
    WHERE tenant_id IS NOT NULL AND finished_at IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_runs_customer_finished_idx;
RESET lock_timeout;
