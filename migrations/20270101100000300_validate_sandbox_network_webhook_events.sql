-- filename: 20270101100000300_validate_sandbox_network_webhook_events.sql
-- migration-compat: expand
-- Validates the CHECK the previous migration widened, in a later transaction,
-- so the scan does not hold the ADD's lock.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhooks VALIDATE CONSTRAINT app_webhooks_scope_chk;

-- +goose Down
-- Validation leaves nothing to undo.
SELECT 1;
