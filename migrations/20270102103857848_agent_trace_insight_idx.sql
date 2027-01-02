-- filename: 20270102103857848_agent_trace_insight_idx.sql
-- migration-compat: expand
-- ADR-20261228150000 amendment 1: the indexes for settling traces and for
-- their alerts, each built without blocking writes, and the digest that loops
-- are found with.
-- +goose NO TRANSACTION

-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';
ALTER TABLE agent_trace_span_contents ADD COLUMN IF NOT EXISTS loop_key text NOT NULL DEFAULT '';
COMMENT ON COLUMN agent_trace_span_contents.loop_key IS
    'ADR-20261228150000 amendment 1: digest of a tool call with its result, times apart. Calls with the same one are repeats. Empty when that cannot be told.';
DROP INDEX CONCURRENTLY IF EXISTS agent_traces_settle_idx;
CREATE INDEX CONCURRENTLY agent_traces_settle_idx ON agent_traces (settle_at) WHERE settle_at IS NOT NULL;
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
DROP INDEX CONCURRENTLY IF EXISTS agent_traces_settle_idx;
DROP INDEX CONCURRENTLY IF EXISTS agent_traces_updated_idx;
DROP INDEX CONCURRENTLY IF EXISTS agent_traces_failed_idx;
DROP INDEX CONCURRENTLY IF EXISTS agent_traces_loop_idx;
ALTER TABLE agent_trace_span_contents DROP COLUMN IF EXISTS loop_key;
RESET lock_timeout;
