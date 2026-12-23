-- filename: 20261221072427200_agent_mcp_notifications.sql
-- migration-compat: expand
-- ADR-20261216063414. NULL until the subscription receipt is published.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_mcp_actions ADD COLUMN IF NOT EXISTS notify_after timestamptz;
CREATE INDEX IF NOT EXISTS agent_mcp_actions_notify ON agent_mcp_actions (notify_after)
    WHERE notify_after IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP INDEX agent_mcp_actions_notify;
ALTER TABLE agent_mcp_actions DROP COLUMN notify_after;
