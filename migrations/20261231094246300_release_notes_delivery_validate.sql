-- filename: 20261231094246300_release_notes_delivery_validate.sql
-- migration-compat: expand
-- Validates the CHECKs the previous migration widened, in a later
-- transaction, so the scan does not hold the ADD's lock.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhooks VALIDATE CONSTRAINT app_webhooks_scope_chk;
ALTER TABLE release_approval_events VALIDATE CONSTRAINT release_approval_events_env_change_event_check;

-- +goose Down
-- Validation leaves nothing to undo.
SELECT 1;
