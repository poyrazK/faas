-- filename: 20261225125553100_sandbox_browser_runs.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261223230500 §8: hosted runs on a browser session. view and confirm
-- are the browser run's own choices, NULL on a desktop's; a browser run may
-- ask a person for a payment; browser_help_status is the action agentd arms
-- and polls while a browser run waits for one. The CHECKs are NOT VALID; the
-- next migration validates them and drops the narrower ones.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS view text;
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS confirm text;
-- +goose StatementBegin
DO $runs$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_desktop_runs'::regclass AND conname = 'sandbox_desktop_runs_browser_check') THEN
    ALTER TABLE sandbox_desktop_runs ADD CONSTRAINT sandbox_desktop_runs_browser_check
      CHECK ((view IS NULL) = (confirm IS NULL) AND (view IS NULL OR view IN ('text', 'screenshots'))
             AND (confirm IS NULL OR confirm IN ('ask', 'never'))) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_desktop_runs'::regclass AND conname = 'sandbox_desktop_runs_help_reason_v2_check') THEN
    ALTER TABLE sandbox_desktop_runs ADD CONSTRAINT sandbox_desktop_runs_help_reason_v2_check
      CHECK (help_reason IS NULL OR help_reason IN ('sign_in', 'verification_code', 'captcha', 'confirmation', 'other', 'payment')) NOT VALID;
  END IF;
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
$runs$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM sandbox_actions WHERE kind = 'browser_help_status';
DELETE FROM sandbox_desktop_runs WHERE view IS NOT NULL;
ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v20_check;
ALTER TABLE sandbox_desktop_runs DROP CONSTRAINT IF EXISTS sandbox_desktop_runs_help_reason_v2_check;
ALTER TABLE sandbox_desktop_runs DROP CONSTRAINT IF EXISTS sandbox_desktop_runs_browser_check;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS confirm;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS view;
