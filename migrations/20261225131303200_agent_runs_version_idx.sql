-- filename: 20261225131303200_agent_runs_version_idx.sql
-- migration-compat: expand
-- ADR-20261223120000 §11: the latest finished runs of an agent version, which
-- a rollout compares.

-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS agent_runs_version_finished_idx;
CREATE INDEX CONCURRENTLY agent_runs_version_finished_idx ON agent_runs (agent_id, agent_version, finished_at DESC)
    WHERE finished_at IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_runs_version_finished_idx;
RESET lock_timeout;
