-- filename: 20261227083532200_outbound_ai_rollout_open_calls_idx.sql
-- migration-compat: expand
-- ADR-20261223121730 amendment 2: outboundd looks for canary calls left open
-- by a lost gateway host. A build that was interrupted leaves an invalid
-- index, so it is dropped first.

-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS outbound_ai_rollout_calls_open_idx;
CREATE INDEX CONCURRENTLY outbound_ai_rollout_calls_open_idx ON outbound_ai_rollout_calls (started_at)
    WHERE finished_at IS NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS outbound_ai_rollout_calls_open_idx;
RESET lock_timeout;
