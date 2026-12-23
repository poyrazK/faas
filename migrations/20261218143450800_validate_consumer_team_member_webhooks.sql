-- migration-compat: expand
-- filename: 20261218143450800_validate_consumer_team_member_webhooks.sql

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhook_event_outbox VALIDATE CONSTRAINT app_webhook_event_outbox_consumer_team_chk;

-- +goose Down
SELECT 1;
