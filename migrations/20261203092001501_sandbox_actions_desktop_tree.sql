-- filename: 20261203092001501_sandbox_actions_desktop_tree.sql
-- migration-compat: expand

-- +goose Up
-- The new CHECK is NOT VALID, so adding it locks sandbox_actions briefly
-- without scanning it. The next migration validates it and drops the
-- previous kind CHECK.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261124075005 amendment 9: a desktop session's accessibility tree and
-- element actions are sandbox_actions rows of desktop_tree and
-- desktop_element. It also admits ADR-20261202083459's browser mcp kind,
-- which no earlier kind CHECK did.
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v4_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v4_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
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
DELETE FROM sandbox_actions WHERE kind IN ('desktop_tree', 'desktop_element');
ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v4_check;
-- +goose StatementEnd
