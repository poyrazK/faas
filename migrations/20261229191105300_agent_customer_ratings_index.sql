-- filename: 20261229191105300_agent_customer_ratings_index.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20261228160000: an account's customer ratings by age, for the summary on
-- its public page. A cancelled build can leave an invalid index before Goose
-- records the version.
DROP INDEX CONCURRENTLY IF EXISTS agent_run_scores_customer_idx;
CREATE INDEX CONCURRENTLY agent_run_scores_customer_idx ON agent_run_scores (account_id, updated_at) WHERE source = 'customer';

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_run_scores_customer_idx;
