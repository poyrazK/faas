-- filename: 20261217122042070_sandbox_workspace_checkpoint.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261214133500. Validate the wider action set in the next migration.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $actions$
BEGIN
  -- A replay after the artifact migration must not narrow the action set.
  IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='sandbox_actions'::regclass
             AND conname='sandbox_actions_kind_v17_check' AND convalidated) THEN
    RETURN;
  END IF;
  -- Keep the installed browser actions across v13, v14 and v15 upgrades and rollbacks.
  IF EXISTS (SELECT 1 FROM pg_constraint
             WHERE conrelid='sandbox_actions'::regclass AND conname='sandbox_actions_kind_v15_check'
               AND pg_get_constraintdef(oid) LIKE '%''request_rules''%') THEN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v16_check') THEN
      ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v16_check
        CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                        'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                        'network', 'console', 'network_body', 'har',
                        'storage_state_import', 'storage_state_export', 'pdf', 'extract', 'drag', 'check', 'request_rules',
                        'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                        'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                        'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element', 'desktop_steps', 'desktop_find_text',
                        'desktop_choose_file',
                        'desktop_request_help', 'desktop_type_secret', 'desktop_help_status',
                        'exec', 'file_read', 'file_write', 'file_list', 'workspace_checkpoint')) NOT VALID;
    END IF;
  ELSIF EXISTS (SELECT 1 FROM pg_constraint
             WHERE conrelid='sandbox_actions'::regclass AND conname='sandbox_actions_kind_v14_check'
               AND pg_get_constraintdef(oid) LIKE '%''drag''%') THEN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v16_check') THEN
      ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v16_check
        CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                        'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                        'network', 'console', 'network_body', 'har',
                        'storage_state_import', 'storage_state_export', 'pdf', 'extract', 'drag', 'check',
                        'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                        'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                        'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element', 'desktop_steps', 'desktop_find_text',
                        'desktop_choose_file',
                        'desktop_request_help', 'desktop_type_secret', 'desktop_help_status',
                        'exec', 'file_read', 'file_write', 'file_list', 'workspace_checkpoint')) NOT VALID;
    END IF;
  ELSE
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v16_check') THEN
      ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v16_check
        CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                        'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                        'network', 'console', 'network_body', 'har',
                        'storage_state_import', 'storage_state_export', 'pdf', 'extract',
                        'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                        'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                        'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element', 'desktop_steps', 'desktop_find_text',
                        'desktop_choose_file',
                        'desktop_request_help', 'desktop_type_secret', 'desktop_help_status',
                        'exec', 'file_read', 'file_write', 'file_list', 'workspace_checkpoint')) NOT VALID;
    END IF;
  END IF;
END
$actions$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DELETE FROM sandbox_actions WHERE kind = 'workspace_checkpoint';
ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v16_check;
-- +goose StatementEnd
