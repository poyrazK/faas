-- filename: 20261222132013130_consumer_statement_agent_tasks.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3c: consumer statements carry completed paid
-- handoffs as fixed-price agent_tasks lines. The check is NOT VALID here;
-- 20261222132013140 validates it.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE api_consumer_usage_statements ADD COLUMN IF NOT EXISTS agent_tasks jsonb NOT NULL DEFAULT '[]'::jsonb;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'api_consumer_usage_statements'::regclass
                 AND conname = 'api_consumer_usage_statements_agent_tasks_check') THEN
    ALTER TABLE api_consumer_usage_statements ADD CONSTRAINT api_consumer_usage_statements_agent_tasks_check
        CHECK (jsonb_typeof(agent_tasks) = 'array') NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE api_consumer_usage_statements DROP COLUMN IF EXISTS agent_tasks;
