-- filename: 20261227145927400_agent_customer_webhooks_validate.sql
-- migration-compat: expand
-- Validates the CHECK 20261227145927300 widened, in a later transaction, so
-- the scan does not hold the ADD's lock.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhooks VALIDATE CONSTRAINT app_webhooks_scope_chk;

-- +goose Down
-- Validation leaves nothing to undo.
SELECT 1;
