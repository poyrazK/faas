-- filename: 20261231090227200_agent_conversation_webhooks_validate.sql
-- migration-compat: expand
-- Validates the CHECK 20261231090227100 widened, in a later transaction, so
-- the scan does not hold the ADD's lock.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhooks VALIDATE CONSTRAINT app_webhooks_scope_chk;

-- +goose Down
-- Validation leaves nothing to undo.
SELECT 1;
