-- filename: 20261206084319200_sandbox_browser_capture_validate.sql
-- migration-compat: expand
-- ADR-20261206083500 §4: validates the kind CHECK added NOT VALID by
-- 20261206084319100, then drops the previous kind CHECK, which refuses the
-- capture read kinds. Each step is its own transaction, so the validation
-- scans under a lock that never blocks writes, and only the drop takes a
-- brief exclusive lock.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_actions VALIDATE CONSTRAINT sandbox_actions_kind_v5_check;

ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v4_check;

-- +goose Down
SET lock_timeout = '5s';
-- The previous kind CHECK comes back NOT VALID: capture rows may exist
-- until 20261206084319100's down deletes them.
-- +goose StatementBegin
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v4_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v4_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                      'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                      'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                      'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element')) NOT VALID;
  END IF;
END
$actions$;
-- +goose StatementEnd
