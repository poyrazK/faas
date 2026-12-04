-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhook_event_outbox DROP CONSTRAINT IF EXISTS app_webhook_event_outbox_event_routing_chk;

-- +goose Down
-- Keep pending receipt notices dispatchable by earlier binaries.
SELECT 1;
