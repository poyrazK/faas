-- filename: 20270102082029300_validate_sandbox_network_webhook_events.sql
-- migration-compat: expand
-- Validates the CHECKs the two migrations before this one added, in a later
-- transaction, so the scans do not hold the ADDs' locks.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhooks VALIDATE CONSTRAINT app_webhooks_scope_chk;
ALTER TABLE sandbox_network_policies VALIDATE CONSTRAINT sandbox_network_policies_upload_limit_mb_check;

-- +goose Down
-- Validation leaves nothing to undo.
SELECT 1;
