-- filename: 20270101112000200_agent_runs_finished_idx.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20270101112000: agentd reads the runs that ended lately, of every account.
-- A cancelled build can leave an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS agent_runs_finished_idx;
CREATE INDEX CONCURRENTLY agent_runs_finished_idx ON agent_runs (finished_at) WHERE finished_at IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS agent_runs_finished_idx;

RESET lock_timeout;
