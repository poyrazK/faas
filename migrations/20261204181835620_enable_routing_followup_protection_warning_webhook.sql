-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhook_event_outbox DROP CONSTRAINT IF EXISTS app_webhook_event_outbox_handler_retry_selection_chk;

-- +goose Down
-- Preserve the webhook vocabulary for deliveries already queued.
SELECT 1;
