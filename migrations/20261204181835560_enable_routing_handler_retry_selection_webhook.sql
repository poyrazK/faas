-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhook_event_outbox DROP CONSTRAINT IF EXISTS app_webhook_event_outbox_retry_handler_chk;

-- +goose Down
-- Leave the widened vocabulary in place across rollback.
SELECT 1;
