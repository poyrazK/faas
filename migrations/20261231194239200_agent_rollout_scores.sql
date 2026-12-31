-- filename: 20261231194239200_agent_rollout_scores.sql
-- migration-compat: expand
-- ADR-20261222121500 amendment 8, ADR-20261223120000 §11: a model's grades are
-- scores with source auto, and a rollout may go back because of them. Each
-- wider CHECK is added NOT VALID under a new name and validated before the old
-- one goes. Every step commits on its own and is guarded, so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE agent_rollouts ADD COLUMN IF NOT EXISTS max_score_drop integer;
ALTER TABLE agent_rollouts ADD COLUMN IF NOT EXISTS settling_since timestamptz;
COMMENT ON COLUMN agent_rollouts.settling_since IS
    'ADR-20261222121500 amendment 8: when only grades were left to wait for. Runs graded later do not hold the rollout up.';
COMMENT ON COLUMN agent_rollouts.max_score_drop IS
    'ADR-20261223120000 §11: points of 100 that the average of a criterion may be below the old version''s; null compares no scores.';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_rollouts'::regclass AND conname = 'agent_rollouts_score_check') THEN
  ALTER TABLE agent_rollouts ADD CONSTRAINT agent_rollouts_score_check CHECK (max_score_drop IS NULL OR max_score_drop BETWEEN 1 AND 100) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_rollouts'::regclass AND conname = 'agent_rollouts_why_check') THEN
  ALTER TABLE agent_rollouts ADD CONSTRAINT agent_rollouts_why_check CHECK (reason IS NULL OR reason IN ('failures', 'spend', 'person', 'score')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE agent_rollouts VALIDATE CONSTRAINT agent_rollouts_score_check;
ALTER TABLE agent_rollouts VALIDATE CONSTRAINT agent_rollouts_why_check;
ALTER TABLE agent_rollouts DROP CONSTRAINT IF EXISTS agent_rollouts_reason_check;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_scores'::regclass AND conname = 'agent_run_scores_by_check') THEN
  ALTER TABLE agent_run_scores ADD CONSTRAINT agent_run_scores_by_check CHECK (source IN ('api', 'user', 'customer', 'auto')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE agent_run_scores VALIDATE CONSTRAINT agent_run_scores_by_check;
ALTER TABLE agent_run_scores DROP CONSTRAINT IF EXISTS agent_run_scores_source_check;
ALTER TABLE agent_run_scores DROP CONSTRAINT IF EXISTS agent_run_scores_source_v2_check;
RESET lock_timeout;

-- +goose Down
-- The wider CHECKs stay: rows that use them may exist.
ALTER TABLE agent_rollouts DROP COLUMN IF EXISTS settling_since;
ALTER TABLE agent_rollouts DROP COLUMN IF EXISTS max_score_drop;
