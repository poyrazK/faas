-- migration-compat: expand
-- filename: 20261217090046900_enable_consumer_team_member_webhooks.sql

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhook_event_outbox DROP CONSTRAINT IF EXISTS app_webhook_event_outbox_handler_retry_protection_warn_chk;

-- +goose Down
-- Preserve the webhook vocabulary for deliveries already queued.
SELECT 1;
