-- filename: 20261211191342100_sandbox_actions_kind_v12.sql
-- migration-compat: expand

-- +goose Up
-- 20261210152323100 (desktop_choose_file) and 20261211163609100 (extract)
-- both added a kind CHECK named sandbox_actions_kind_v11_check behind IF NOT
-- EXISTS, so whichever ran second added nothing: on a database that ran
-- desktop_choose_file first the v11 CHECK refuses extract. v12 takes every
-- kind of both. It is NOT VALID, so adding it locks sandbox_actions briefly
-- without scanning it; the next migration validates it and drops v11.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v12_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v12_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                      'network', 'console', 'network_body', 'har',
                      'storage_state_import', 'storage_state_export', 'pdf', 'extract',
                      'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                      'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                      'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element', 'desktop_steps', 'desktop_find_text',
                      'desktop_choose_file',
                      'exec', 'file_read', 'file_write', 'file_list')) NOT VALID;
  END IF;
END
$actions$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v12_check;
-- +goose StatementEnd
