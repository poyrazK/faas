-- filename: 20261211074236100_sandbox_browser_extract.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261210083758 §1–§3: extract is a sandbox_actions kind. Between the
-- guest reading the page and the action ending, the page text and the
-- caller's schema wait in sandbox_extractions: agentd inserts a row when the
-- guest answers, outboundd's worker claims it, runs the model call on the
-- caller's AI gateway integration and writes the data or the error, and
-- agentd ends the action and deletes the row, page text with it. The kind
-- CHECK is NOT VALID, so the brief lock never scans sandbox_actions; the
-- next migration validates it and drops the previous one.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v11_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v11_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                      'network', 'console', 'network_body', 'har',
                      'storage_state_import', 'storage_state_export', 'pdf', 'extract',
                      'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                      'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                      'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element', 'desktop_steps', 'desktop_find_text',
                      'exec', 'file_read', 'file_write', 'file_list')) NOT VALID;
  END IF;
END
$actions$;
-- +goose StatementEnd

CREATE TABLE IF NOT EXISTS sandbox_extractions (
 action_id uuid PRIMARY KEY REFERENCES sandbox_actions(id) ON DELETE CASCADE,
 session_id uuid NOT NULL,
 account_id uuid NOT NULL,
 integration_id uuid NOT NULL,
 model text NOT NULL CHECK (char_length(model) BETWEEN 1 AND 200),
 schema jsonb NOT NULL CHECK (jsonb_typeof(schema) = 'object' AND octet_length(schema::text) <= 32768),
 instruction text NOT NULL DEFAULT '' CHECK (char_length(instruction) <= 2000),
 page_url text NOT NULL CHECK (char_length(page_url) <= 8192),
 page_title text NOT NULL DEFAULT '' CHECK (char_length(page_title) <= 1000),
 page_text text NOT NULL CHECK (octet_length(page_text) <= 196608),
 page_truncated boolean NOT NULL DEFAULT false,
 state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'running', 'done')),
 claimed_at timestamptz,
 data jsonb CHECK (data IS NULL OR octet_length(data::text) <= 131072),
 error_code text CHECK (error_code IS NULL OR error_code ~ '^[a-z0-9_]{1,64}$'),
 error_detail text CHECK (error_detail IS NULL OR char_length(error_detail) <= 8192),
 ai_request_id text CHECK (ai_request_id IS NULL OR char_length(ai_request_id) BETWEEN 1 AND 128),
 input_tokens bigint NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
 output_tokens bigint NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
 calls integer NOT NULL DEFAULT 0 CHECK (calls BETWEEN 0 AND 2),
 created_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz,
 CONSTRAINT sandbox_extractions_claim_check CHECK ((state = 'pending') = (claimed_at IS NULL)),
 CONSTRAINT sandbox_extractions_done_check CHECK ((state = 'done') = (finished_at IS NOT NULL)
   AND (state <> 'done' OR (data IS NULL) <> (error_code IS NULL)))
);
CREATE INDEX IF NOT EXISTS sandbox_extractions_pending_idx ON sandbox_extractions (created_at) WHERE state <> 'done';

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DROP TABLE IF EXISTS sandbox_extractions;
DELETE FROM sandbox_actions WHERE kind = 'extract';
ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v11_check;
-- +goose StatementEnd
