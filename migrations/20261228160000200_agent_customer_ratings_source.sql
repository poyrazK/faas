-- filename: 20261228160000200_agent_customer_ratings_source.sql
-- migration-compat: expand
-- ADR-20261228160000: a run's customer rates it. The wider source CHECK is
-- added NOT VALID under a new name and validated before the old one goes.
-- Every step commits on its own and is guarded, so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_scores'::regclass AND conname = 'agent_run_scores_source_v2_check') THEN
  ALTER TABLE agent_run_scores ADD CONSTRAINT agent_run_scores_source_v2_check CHECK (source IN ('api', 'user', 'customer')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE agent_run_scores VALIDATE CONSTRAINT agent_run_scores_source_v2_check;
ALTER TABLE agent_run_scores DROP CONSTRAINT IF EXISTS agent_run_scores_source_check;
-- An account's ratings by age. A cancelled build can leave an invalid index
-- before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS agent_run_scores_customer_idx;
CREATE INDEX CONCURRENTLY agent_run_scores_customer_idx ON agent_run_scores (account_id, updated_at) WHERE source = 'customer';
RESET lock_timeout;

-- +goose Down
-- The wider CHECK stays: ratings that use it may exist.
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_run_scores_customer_idx;
RESET lock_timeout;
