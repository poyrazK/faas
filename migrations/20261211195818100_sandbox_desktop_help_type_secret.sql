-- filename: 20261211195818100_sandbox_desktop_help_type_secret.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261124075005 amendment 27: gregale_desktop's request_help and
-- type_secret actions are sandbox_actions rows of desktop_request_help and
-- desktop_type_secret. The new kind CHECK is NOT VALID, so adding it locks
-- sandbox_actions briefly without scanning it; the next migration validates
-- it and drops the previous one. It also carries extract: 20261211163609100
-- named its CHECK kind_v11 as 20261210152323100 (choose_file) had, so its
-- IF NOT EXISTS skipped and the live kind_v11 refuses extract rows.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v12_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v12_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                      'network', 'console', 'network_body', 'har',
                      'storage_state_import', 'storage_state_export', 'pdf', 'extract',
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

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DELETE FROM sandbox_actions WHERE kind IN ('desktop_request_help', 'desktop_type_secret');
ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v12_check;
-- +goose StatementEnd
