-- filename: 20261206152828200_sandbox_browser_dialogs_validate.sql
-- migration-compat: expand
-- ADR-20261206152828 §2: validates the browser_dialogs CHECK added NOT VALID
-- by 20261206152828100, outside a transaction, so the scan runs under a lock
-- that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_browser_dialogs_check;

-- +goose Down
-- Nothing to undo: 20261206152828100's down drops the CHECK.
SELECT 1;
