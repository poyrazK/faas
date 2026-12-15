-- filename: 20261215173752090_agent_artifact_actions.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261214153100. Validate the wider action set in the next migration.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $actions$
BEGIN
  -- Preserve the browser action set of the installed release on either upgrade path.
  IF EXISTS (SELECT 1 FROM pg_constraint
             WHERE conrelid='sandbox_actions'::regclass AND conname='sandbox_actions_kind_v15_check'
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
                        'desktop_request_help', 'desktop_type_secret',
                        'exec', 'file_read', 'file_write', 'file_list', 'workspace_checkpoint', 'artifact_save', 'artifact_import')) NOT VALID;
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
                        'desktop_request_help', 'desktop_type_secret',
                        'exec', 'file_read', 'file_write', 'file_list', 'workspace_checkpoint', 'artifact_save', 'artifact_import')) NOT VALID;
    END IF;
  END IF;
END
$actions$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DELETE FROM sandbox_actions WHERE kind IN ('artifact_save','artifact_import');
ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v16_check;
-- +goose StatementEnd
