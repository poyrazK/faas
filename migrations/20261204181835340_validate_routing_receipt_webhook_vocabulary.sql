-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhook_event_outbox VALIDATE CONSTRAINT app_webhook_event_outbox_receipt_watch_chk;

-- +goose Down
SELECT 1;
