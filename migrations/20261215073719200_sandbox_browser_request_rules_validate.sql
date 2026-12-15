-- filename: 20261215073719200_sandbox_browser_request_rules_validate.sql
-- migration-compat: expand
-- ADR-20261214102716 §8: validates the CHECKs added NOT VALID by
-- 20261215073719100, then drops kind CHECK v14, which refuses request_rules. Each
-- step is its own transaction, so the validations scan under a lock that
-- never blocks writes, and only the drop takes a brief exclusive lock.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_browser_request_rules_check;

ALTER TABLE sandbox_actions VALIDATE CONSTRAINT sandbox_actions_kind_v15_check;

ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v14_check;

-- +goose Down
SET lock_timeout = '5s';
-- v14 comes back NOT VALID: request_rules rows may exist until
-- 20261215073719100's down deletes them.
-- +goose StatementBegin
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v14_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v14_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                      'network', 'console', 'network_body', 'har',
                      'storage_state_import', 'storage_state_export', 'pdf', 'extract', 'drag', 'check',
                      'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                      'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                      'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element', 'desktop_steps', 'desktop_find_text',
                      'desktop_choose_file',
                      'desktop_request_help', 'desktop_type_secret',
                      'exec', 'file_read', 'file_write', 'file_list')) NOT VALID;
  END IF;
END
$actions$;
-- +goose StatementEnd
