-- filename: 20270101112000400_sandbox_jobs_ended_idx.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20270101112000: agentd reads the jobs that ended lately, of every account.
-- A cancelled build can leave an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS sandbox_jobs_ended_idx;
CREATE INDEX CONCURRENTLY sandbox_jobs_ended_idx ON sandbox_jobs (updated_at) WHERE state IN ('succeeded', 'failed', 'cancelled');

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS sandbox_jobs_ended_idx;

RESET lock_timeout;
