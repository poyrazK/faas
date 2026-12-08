-- filename: 20261208100512200_sandbox_desktop_steps_validate.sql
-- migration-compat: expand
-- ADR-20261124075005 amendment 23: validates the kind CHECK added NOT VALID
-- by 20261208100512100, then drops the previous kind CHECK, which refuses
-- desktop_steps. Each step is its own transaction, so the validation scans
-- under a lock that never blocks writes, and only the drop takes a brief
-- exclusive lock.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_actions VALIDATE CONSTRAINT sandbox_actions_kind_v8_check;

ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v7_check;

-- +goose Down
SET lock_timeout = '5s';
-- The previous kind CHECK comes back NOT VALID: desktop_steps rows may
-- exist until 20261208100512100's down deletes them.
-- +goose StatementBegin
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v7_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v7_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                      'network', 'console', 'network_body', 'har',
                      'storage_state_import', 'storage_state_export',
                      'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                      'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                      'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element',
                      'exec', 'file_read', 'file_write', 'file_list')) NOT VALID;
  END IF;
END
$actions$;
-- +goose StatementEnd
