-- filename: 20261209180000200_sandbox_browser_pdf_validate.sql
-- migration-compat: expand
-- ADR-20261208072512 §2–§3: validates the CHECKs added NOT VALID by
-- 20261209180000100, drops the previous kind CHECK, which refuses pdf, and
-- builds the index agentd's PDF sweep finds a session's kept PDFs through.
-- Each step is its own transaction, so the validations scan under a lock
-- that never blocks writes, only the drop takes a brief exclusive lock, and
-- the index is built concurrently.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_actions VALIDATE CONSTRAINT sandbox_actions_kind_v10_check;

ALTER TABLE sandbox_actions VALIDATE CONSTRAINT sandbox_actions_pdf_key_check;

ALTER TABLE sandbox_actions VALIDATE CONSTRAINT sandbox_actions_pdf_bytes_check;

ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v9_check;

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'sandbox_actions_pdfs_idx' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX sandbox_actions_pdfs_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS sandbox_actions_pdfs_idx
    ON sandbox_actions (session_id) WHERE pdf_key IS NOT NULL;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS sandbox_actions_pdfs_idx;
-- The previous kind CHECK comes back NOT VALID: pdf rows may exist until
-- 20261209180000100's down deletes them.
-- +goose StatementBegin
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v9_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v9_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                      'network', 'console', 'network_body', 'har',
                      'storage_state_import', 'storage_state_export',
                      'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                      'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                      'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element', 'desktop_steps', 'desktop_find_text',
                      'exec', 'file_read', 'file_write', 'file_list')) NOT VALID;
  END IF;
END
$actions$;
-- +goose StatementEnd
