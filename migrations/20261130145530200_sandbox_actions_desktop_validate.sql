-- filename: 20261130145530200_sandbox_actions_desktop_validate.sql
-- migration-compat: expand
-- ADR-20261124075005 amendment 4: validates the desktop kind CHECK added
-- NOT VALID by 20261130145530100, then drops the previous kind CHECK,
-- which refuses the desktop kinds. Each step is its own transaction, so
-- the validation scans under a lock that never blocks writes, and only the
-- drop takes a brief exclusive lock.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_actions VALIDATE CONSTRAINT sandbox_actions_kind_v3_check;

ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v2_check;

-- +goose Down
SET lock_timeout = '5s';
-- The previous kind CHECK comes back NOT VALID: desktop rows may exist
-- until 20261130145530100's down deletes them.
-- +goose StatementBegin
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v2_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v2_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close')) NOT VALID;
  END IF;
END
$actions$;
-- +goose StatementEnd
