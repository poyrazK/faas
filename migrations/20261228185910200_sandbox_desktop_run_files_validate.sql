-- filename: 20261228185910200_sandbox_desktop_run_files_validate.sql
-- migration-compat: expand
-- ADR-20261215080439 amendment 8: validates the CHECKs 20261228185910100 added,
-- each in its own transaction so the scan never blocks writes, before briefly
-- locking to drop the narrower kind CHECK.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_desktop_runs VALIDATE CONSTRAINT sandbox_desktop_runs_files_check;

ALTER TABLE sandbox_actions VALIDATE CONSTRAINT sandbox_actions_kind_v21_check;

ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v20_check;

-- +goose Down
SET lock_timeout = '5s';
-- Rows with the new kind may exist until 20261228185910100 rolls back, so the
-- narrower CHECK comes back NOT VALID.
-- +goose StatementBegin
DO $files$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v20_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v20_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                      'network', 'console', 'network_body', 'har',
                      'storage_state_import', 'storage_state_export', 'pdf', 'extract', 'drag', 'check', 'request_rules', 'request_help',
                      'type_secret', 'browser_help_status',
                      'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                      'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                      'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element', 'desktop_steps', 'desktop_find_text',
                      'desktop_choose_file',
                      'desktop_request_help', 'desktop_type_secret', 'desktop_help_status',
                      'exec', 'file_read', 'file_write', 'file_list', 'workspace_checkpoint', 'artifact_save', 'artifact_import')) NOT VALID;
  END IF;
END
$files$;
-- +goose StatementEnd
