-- filename: 20261228185910100_sandbox_desktop_run_files.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261215080439 amendment 8: files a one-call desktop run leaves.
-- files_mode, set as the run is recorded, says that it has an output folder.
-- outboundd puts how the run ends in ending and hands it to agentd, which
-- stores the folder's files and ends the run with them. files lists what was
-- stored, with each storage key; files_deleted_at is when agentd's sweep
-- deleted the contents. The kind CHECK is NOT VALID; the next migration
-- validates it and drops the narrower one.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS files_mode text;
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS ending jsonb;
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS files jsonb;
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS files_left_out integer NOT NULL DEFAULT 0;
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS files_error text;
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS files_deleted_at timestamptz;
-- +goose StatementBegin
DO $files$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_desktop_runs'::regclass AND conname = 'sandbox_desktop_runs_files_check') THEN
    ALTER TABLE sandbox_desktop_runs ADD CONSTRAINT sandbox_desktop_runs_files_check
      CHECK ((files_mode IS NULL OR files_mode IN ('folder', 'downloads'))
             AND (ending IS NULL OR (files_mode IS NOT NULL AND jsonb_typeof(ending) = 'object' AND ending->>'state' IN ('succeeded', 'failed')))
             AND (files IS NULL OR (jsonb_typeof(files) = 'array' AND octet_length(files::text) <= 131072))
             AND files_left_out >= 0
             AND (files_error IS NULL OR char_length(files_error) BETWEEN 1 AND 1000)) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v21_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v21_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                      'network', 'console', 'network_body', 'har',
                      'storage_state_import', 'storage_state_export', 'pdf', 'extract', 'drag', 'check', 'request_rules', 'request_help',
                      'type_secret', 'browser_help_status',
                      'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                      'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                      'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element', 'desktop_steps', 'desktop_find_text',
                      'desktop_choose_file',
                      'desktop_request_help', 'desktop_type_secret', 'desktop_help_status', 'desktop_run_files',
                      'exec', 'file_read', 'file_write', 'file_list', 'workspace_checkpoint', 'artifact_save', 'artifact_import')) NOT VALID;
  END IF;
END
$files$;
-- +goose StatementEnd

-- +goose Down
-- The artifact store's sandbox-run-files/ objects are no longer found: delete
-- that prefix too.
SET LOCAL lock_timeout = '5s';
DELETE FROM sandbox_actions WHERE kind = 'desktop_run_files';
ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v21_check;
ALTER TABLE sandbox_desktop_runs DROP CONSTRAINT IF EXISTS sandbox_desktop_runs_files_check;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS files_deleted_at;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS files_error;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS files_left_out;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS files;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS ending;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS files_mode;
