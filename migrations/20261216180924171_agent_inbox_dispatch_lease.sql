-- filename: 20261216180924171_agent_inbox_dispatch_lease.sql
-- migration-compat: expand
-- A dispatch may still be running before it creates a durable callback.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_inbox_calls ADD COLUMN IF NOT EXISTS dispatch_until timestamptz;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_inbox_calls DROP COLUMN IF EXISTS dispatch_until;
