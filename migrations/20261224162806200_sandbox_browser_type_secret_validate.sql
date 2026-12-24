-- filename: 20261224162806200_sandbox_browser_type_secret_validate.sql
-- migration-compat: expand
-- ADR-20261202083459 amendment 2: validates the CHECK 20261224162806100
-- added, in its own transaction so the scan never blocks writes, before
-- briefly locking to drop the narrower one it replaces.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_actions VALIDATE CONSTRAINT sandbox_actions_kind_v19_check;

ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v18_check;

-- +goose Down
SET lock_timeout = '5s';
-- type_secret rows may exist until 20261224162806100 rolls back, so the
-- narrower CHECK comes back NOT VALID.
-- +goose StatementBegin
DO $secret$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v18_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v18_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                      'network', 'console', 'network_body', 'har',
                      'storage_state_import', 'storage_state_export', 'pdf', 'extract', 'drag', 'check', 'request_rules', 'request_help',
                      'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                      'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                      'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element', 'desktop_steps', 'desktop_find_text',
                      'desktop_choose_file',
                      'desktop_request_help', 'desktop_type_secret', 'desktop_help_status',
                      'exec', 'file_read', 'file_write', 'file_list', 'workspace_checkpoint', 'artifact_save', 'artifact_import')) NOT VALID;
  END IF;
END
$secret$;
-- +goose StatementEnd
