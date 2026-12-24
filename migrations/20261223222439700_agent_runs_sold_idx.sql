-- filename: 20261223222439700_agent_runs_sold_idx.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20261222164500 slice 4: a platform tenant's runs of sold agents, newest
-- first, and how many it had today. A cancelled concurrent build can leave an
-- invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS agent_runs_sold_idx;
CREATE INDEX CONCURRENTLY agent_runs_sold_idx
    ON agent_runs (tenant_id, queued_at DESC, id DESC)
    WHERE offer_revision IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_runs_sold_idx;
RESET lock_timeout;
