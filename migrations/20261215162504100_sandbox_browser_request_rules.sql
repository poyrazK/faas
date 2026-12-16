-- filename: 20261215162504100_sandbox_browser_request_rules.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261214102716 §3, §8: a browser session's request rules. The list is
-- {request_rules, block_resource_types} as JSON, NULL when there are none,
-- as on rows older binaries wrote; each live PUT bumps the revision and the
-- guest's answer records the one it runs. request_rules is a
-- sandbox_actions kind (CHECK v15). The CHECKs are NOT VALID, so adding
-- them locks each table briefly without scanning it; the next migration
-- validates them and drops v14.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS browser_request_rules jsonb;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS browser_request_rules_revision bigint NOT NULL DEFAULT 0;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS browser_request_rules_applied bigint NOT NULL DEFAULT 0;
-- +goose StatementBegin
DO $rules$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_sessions'::regclass AND conname = 'sandbox_sessions_browser_request_rules_check') THEN
    ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_browser_request_rules_check
      CHECK ((browser_request_rules IS NULL OR jsonb_typeof(browser_request_rules) = 'object')
             AND browser_request_rules_applied >= 0
             AND browser_request_rules_revision >= browser_request_rules_applied) NOT VALID;
  END IF;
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
END
$rules$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DELETE FROM sandbox_actions WHERE kind = 'request_rules';
ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v15_check;
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_browser_request_rules_check;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS browser_request_rules_applied;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS browser_request_rules_revision;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS browser_request_rules;
-- +goose StatementEnd
