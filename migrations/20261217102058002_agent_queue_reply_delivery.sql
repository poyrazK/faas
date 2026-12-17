-- filename: 20261217102058002_agent_queue_reply_delivery.sql
-- migration-compat: expand
-- The queue receipt records the operation. Its answer commits later, with
-- the inbox append, and must survive eviction from realtime history.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_queue_calls ADD COLUMN IF NOT EXISTS answered_at timestamptz;
ALTER TABLE agent_result_calls ADD COLUMN IF NOT EXISTS answered_at timestamptz;
ALTER TABLE agent_worker_pool_calls ADD COLUMN IF NOT EXISTS answered_at timestamptz;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_worker_pool_calls DROP COLUMN IF EXISTS answered_at;
ALTER TABLE agent_result_calls DROP COLUMN IF EXISTS answered_at;
ALTER TABLE agent_queue_calls DROP COLUMN IF EXISTS answered_at;
