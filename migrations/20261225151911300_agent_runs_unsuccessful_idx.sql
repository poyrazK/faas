-- filename: 20261225151911300_agent_runs_unsuccessful_idx.sql
-- migration-compat: expand
-- ADR-20261225110748 step 1: the agent_run_failures alert counts an agent's
-- failed runs by when they finished, and the schedule check reads how a
-- scheduled run ended. A build that was interrupted leaves an invalid index,
-- so it is dropped first.

-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS agent_runs_unsuccessful_idx;
CREATE INDEX CONCURRENTLY agent_runs_unsuccessful_idx ON agent_runs (agent_id, finished_at DESC)
    WHERE state IN ('failed', 'timed_out', 'out_of_memory', 'cancelled') AND trigger NOT IN ('dev', 'test');

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_runs_unsuccessful_idx;
RESET lock_timeout;
