-- filename: 20261215173752080_sandbox_workspace_checkpoint_validate.sql
-- migration-compat: expand
-- Validate before briefly taking the exclusive lock to drop the previous constraint.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='sandbox_actions'::regclass
                 AND conname='sandbox_actions_kind_v17_check' AND convalidated) THEN
    ALTER TABLE sandbox_actions VALIDATE CONSTRAINT sandbox_actions_kind_v16_check;
  END IF;
END $actions$;
-- +goose StatementEnd

ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v13_check,
    DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v14_check,
    DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v15_check;

-- +goose Down
SET lock_timeout = '5s';
-- Checkpoint actions may still exist until 20261215173752070 rolls back.
-- +goose StatementBegin
DO $actions$
BEGIN
  -- Keep the installed browser actions across v13, v14 and v15 upgrades and rollbacks.
  IF EXISTS (SELECT 1 FROM pg_constraint
             WHERE conrelid='sandbox_actions'::regclass AND conname='sandbox_actions_kind_v16_check'
               AND pg_get_constraintdef(oid) LIKE '%''request_rules''%') THEN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v15_check') THEN
      ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v15_check
        CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                        'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                        'network', 'console', 'network_body', 'har',
                        'storage_state_import', 'storage_state_export', 'pdf', 'extract', 'drag', 'check', 'request_rules',
                        'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                        'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                        'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element', 'desktop_steps', 'desktop_find_text',
                        'desktop_choose_file',
                        'desktop_request_help', 'desktop_type_secret',
                        'exec', 'file_read', 'file_write', 'file_list')) NOT VALID;
    END IF;
  ELSIF EXISTS (SELECT 1 FROM pg_constraint
             WHERE conrelid='sandbox_actions'::regclass AND conname='sandbox_actions_kind_v16_check'
               AND pg_get_constraintdef(oid) LIKE '%''drag''%') THEN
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
  ELSE
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v13_check') THEN
      ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v13_check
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
  END IF;
END
$actions$;
-- +goose StatementEnd
