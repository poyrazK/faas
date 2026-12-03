-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhook_event_outbox DROP CONSTRAINT IF EXISTS app_webhook_event_outbox_receipt_watch_chk;

-- +goose Down
-- Keep pending recovery notices dispatchable by earlier binaries.
SELECT 1;
