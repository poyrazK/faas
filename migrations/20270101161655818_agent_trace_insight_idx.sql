-- filename: 20270101161655818_agent_trace_insight_idx.sql
-- migration-compat: expand
-- ADR-20261228150000 amendment 1: the indexes for settling traces and for
-- their alerts. Each is built without blocking writes.
-- +goose NO TRANSACTION

-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_traces_unsettled_idx;
CREATE INDEX CONCURRENTLY agent_traces_unsettled_idx ON agent_traces (unsettled_since) WHERE unsettled_since IS NOT NULL;
DROP INDEX CONCURRENTLY IF EXISTS agent_traces_updated_idx;
CREATE INDEX CONCURRENTLY agent_traces_updated_idx ON agent_traces (account_id, updated_at);
DROP INDEX CONCURRENTLY IF EXISTS agent_traces_failed_idx;
CREATE INDEX CONCURRENTLY agent_traces_failed_idx ON agent_traces (account_id, failed_at) WHERE failed_at IS NOT NULL;
DROP INDEX CONCURRENTLY IF EXISTS agent_traces_loop_idx;
CREATE INDEX CONCURRENTLY agent_traces_loop_idx ON agent_traces (account_id, loop_at) WHERE loop_at IS NOT NULL;
RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_traces_unsettled_idx;
DROP INDEX CONCURRENTLY IF EXISTS agent_traces_updated_idx;
DROP INDEX CONCURRENTLY IF EXISTS agent_traces_failed_idx;
DROP INDEX CONCURRENTLY IF EXISTS agent_traces_loop_idx;
RESET lock_timeout;
