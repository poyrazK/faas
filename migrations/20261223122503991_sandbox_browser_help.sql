-- filename: 20261223122503991_sandbox_browser_help.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261202083459 amendment 1: a browser agent's request_help action and
-- the browser_help challenge it leaves, with its own reason, payment. The
-- wider CHECKs are added beside the installed ones, NOT VALID; the next
-- migration validates them and drops those.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $help$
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
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_browser_challenges'::regclass AND conname = 'sandbox_browser_challenges_kind_v2_check') THEN
    ALTER TABLE sandbox_browser_challenges ADD CONSTRAINT sandbox_browser_challenges_kind_v2_check
      CHECK (kind IN ('captcha', 'desktop_help', 'browser_help')) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_browser_challenges'::regclass AND conname = 'sandbox_browser_challenges_reason_v2_check') THEN
    ALTER TABLE sandbox_browser_challenges ADD CONSTRAINT sandbox_browser_challenges_reason_v2_check
      CHECK ((kind = 'captcha') = (reason IS NULL)
             AND (reason IS NULL OR reason IN ('sign_in', 'verification_code', 'captcha', 'confirmation', 'other', 'payment'))) NOT VALID;
  END IF;
END
$help$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM sandbox_actions WHERE kind = 'request_help';
DELETE FROM sandbox_browser_challenges WHERE kind = 'browser_help';
ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v18_check;
ALTER TABLE sandbox_browser_challenges DROP CONSTRAINT IF EXISTS sandbox_browser_challenges_kind_v2_check;
ALTER TABLE sandbox_browser_challenges DROP CONSTRAINT IF EXISTS sandbox_browser_challenges_reason_v2_check;
