-- filename: 20261231120408300_agent_charge_disputes_validate.sql
-- migration-compat: expand
-- Validates the CHECK 20261231120408200 widened, in a later transaction, so
-- the scan does not hold the ADD's lock.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhooks VALIDATE CONSTRAINT app_webhooks_scope_chk;

-- +goose Down
-- Validation leaves nothing to undo.
SELECT 1;
