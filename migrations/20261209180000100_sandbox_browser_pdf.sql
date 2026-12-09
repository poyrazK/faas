-- filename: 20261209180000100_sandbox_browser_pdf.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261208072512 §2–§3: pdf is a sandbox_actions kind, and a pdf
-- action keeps a copy of its PDF in the artifact store at pdf_key until
-- agentd's sweep deletes it a day after the session ends and clears the
-- key. The columns are nullable, so older binaries keep working; adding
-- them rewrites no rows. The CHECKs are NOT VALID, so the brief lock never
-- scans the table; the next migration validates them, drops the previous
-- kind CHECK and builds the sweep's index concurrently.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE sandbox_actions
    ADD COLUMN IF NOT EXISTS pdf_key text,
    ADD COLUMN IF NOT EXISTS pdf_bytes bigint;
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v10_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v10_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                      'network', 'console', 'network_body', 'har',
                      'storage_state_import', 'storage_state_export', 'pdf',
                      'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                      'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                      'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element', 'desktop_steps', 'desktop_find_text',
                      'exec', 'file_read', 'file_write', 'file_list')) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_pdf_key_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_pdf_key_check
      CHECK (pdf_key IS NULL OR pdf_key ~ '^sandbox-pdfs/[0-9a-f-]{36}/[0-9a-f-]{36}/[0-9a-f-]{36}\.pdf$') NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_pdf_bytes_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_pdf_bytes_check
      CHECK (pdf_bytes IS NULL OR pdf_bytes BETWEEN 1 AND 26214400) NOT VALID;
  END IF;
END
$actions$;
-- +goose StatementEnd

-- +goose Down
-- Rolling back forgets the keys of kept PDFs, so agentd's sweep can no
-- longer find them: delete the artifact store's sandbox-pdfs/ prefix too.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DELETE FROM sandbox_actions WHERE kind = 'pdf';
ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v10_check;
ALTER TABLE sandbox_actions
    DROP COLUMN IF EXISTS pdf_bytes,
    DROP COLUMN IF EXISTS pdf_key;
-- +goose StatementEnd
