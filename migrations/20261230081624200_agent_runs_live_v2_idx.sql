-- filename: 20261230081624200_agent_runs_live_v2_idx.sql
-- migration-compat: expand
-- ADR-20261225110748 step 2: verifying runs count as live, so the partial
-- index of live runs covers them. The previous release's queries name fewer
-- states and use the new index too. A build that was interrupted leaves an
-- invalid index, so it is dropped first.

-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS agent_runs_live_v2_idx;
CREATE INDEX CONCURRENTLY agent_runs_live_v2_idx ON agent_runs (account_id, state)
    WHERE state IN ('queued', 'starting', 'running', 'verifying', 'delivering');
DROP INDEX CONCURRENTLY IF EXISTS agent_runs_live_idx;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
-- Forward-only: the new index serves every query the old one did.
SELECT 1;
