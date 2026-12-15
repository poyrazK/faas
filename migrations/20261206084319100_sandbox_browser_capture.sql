-- filename: 20261206084319100_sandbox_browser_capture.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261206083500: a browser session's network and console capture.
-- browser_capture_bodies says the session keeps bodies (§3); a constant
-- default adds the column without rewriting the table. The capture read
-- kinds are sandbox_actions rows of network, console, network_body and har
-- (§4). The new kind CHECK is NOT VALID, so adding it locks sandbox_actions
-- briefly without scanning it; the next migration validates it and drops
-- the previous one.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS browser_capture_bodies boolean NOT NULL DEFAULT false;
-- +goose StatementBegin
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v5_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v5_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                      'network', 'console', 'network_body', 'har',
                      'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                      'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                      'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element')) NOT VALID;
  END IF;
END
$actions$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DELETE FROM sandbox_actions WHERE kind IN ('network', 'console', 'network_body', 'har');
ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v5_check;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS browser_capture_bodies;
-- +goose StatementEnd
