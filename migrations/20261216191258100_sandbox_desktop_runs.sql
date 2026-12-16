-- filename: 20261216191258100_sandbox_desktop_runs.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261215080439 §1–§7: hosted computer-use runs on a desktop session.
-- apid records a run (queued) and cancels it; outboundd's worker claims a
-- queued or thinking run, asks the model on the caller's AI gateway
-- integration and stores the turn as the run's next step (acting) or ends
-- the run; agentd, which holds the session, runs the step's tool calls as
-- session actions and stores their results (thinking), or waits for a
-- person (waiting_for_person). desktop_help_status is the read-only action
-- agentd polls while a run waits. The kind CHECK is NOT VALID, so the brief
-- lock never scans sandbox_actions; the next migration validates it and
-- drops v15.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v16_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v16_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close', 'mcp',
                      'network', 'console', 'network_body', 'har',
                      'storage_state_import', 'storage_state_export', 'pdf', 'extract', 'drag', 'check', 'request_rules',
                      'desktop_screenshot', 'desktop_click', 'desktop_move', 'desktop_drag', 'desktop_mouse_down',
                      'desktop_mouse_up', 'desktop_scroll', 'desktop_type', 'desktop_key', 'desktop_launch',
                      'desktop_open', 'desktop_windows', 'desktop_tree', 'desktop_element', 'desktop_steps', 'desktop_find_text',
                      'desktop_choose_file',
                      'desktop_request_help', 'desktop_type_secret', 'desktop_help_status',
                      'exec', 'file_read', 'file_write', 'file_list')) NOT VALID;
  END IF;
END
$actions$;
-- +goose StatementEnd

CREATE TABLE IF NOT EXISTS sandbox_desktop_runs (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 session_id uuid NOT NULL REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 idempotency_key text NOT NULL CHECK (char_length(idempotency_key) BETWEEN 1 AND 255),
 goal text NOT NULL CHECK (char_length(goal) BETWEEN 1 AND 8000),
 integration_id uuid NOT NULL,
 model text NOT NULL CHECK (char_length(model) BETWEEN 1 AND 200),
 schema jsonb CHECK (schema IS NULL OR (jsonb_typeof(schema) = 'object' AND octet_length(schema::text) <= 32768)),
 max_steps integer NOT NULL CHECK (max_steps BETWEEN 1 AND 100),
 -- The names, sites and TOTP flags of the session's typed credentials, never
 -- a value (§3): outboundd lists them to the model without the sealed blob.
 typed_credentials jsonb NOT NULL DEFAULT '[]'::jsonb
   CHECK (jsonb_typeof(typed_credentials) = 'array' AND octet_length(typed_credentials::text) <= 32768),
 steps integer NOT NULL DEFAULT 0 CHECK (steps >= 0 AND steps <= max_steps),
 state text NOT NULL DEFAULT 'queued'
   CHECK (state IN ('queued', 'thinking', 'acting', 'waiting_for_person', 'succeeded', 'failed', 'cancelled')),
 claimed_at timestamptz,
 help_reason text CHECK (help_reason IS NULL OR help_reason IN ('sign_in', 'verification_code', 'captcha', 'confirmation', 'other')),
 help_asked_at timestamptz,
 answer text CHECK (answer IS NULL OR octet_length(answer) <= 65536),
 data jsonb CHECK (data IS NULL OR octet_length(data::text) <= 131072),
 error_code text CHECK (error_code IS NULL OR error_code ~ '^[a-z0-9_]{1,64}$'),
 error_detail text CHECK (error_detail IS NULL OR char_length(error_detail) <= 8192),
 calls integer NOT NULL DEFAULT 0 CHECK (calls >= 0),
 input_tokens bigint NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
 output_tokens bigint NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
 cache_read_tokens bigint NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz,
 CONSTRAINT sandbox_desktop_runs_idempotency_key UNIQUE (session_id, idempotency_key),
 CONSTRAINT sandbox_desktop_runs_finished_check
   CHECK ((state IN ('succeeded', 'failed', 'cancelled')) = (finished_at IS NOT NULL)),
 CONSTRAINT sandbox_desktop_runs_help_check
   CHECK ((state = 'waiting_for_person') <= (help_reason IS NOT NULL AND help_asked_at IS NOT NULL)),
 CONSTRAINT sandbox_desktop_runs_outcome_check
   CHECK (state <> 'succeeded' OR ((answer IS NULL) <> (data IS NULL) AND error_code IS NULL)),
 CONSTRAINT sandbox_desktop_runs_failure_check
   CHECK (state <> 'failed' OR error_code IS NOT NULL)
);
-- One active run per session (§1).
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_desktop_runs_active_idx ON sandbox_desktop_runs (session_id)
  WHERE state IN ('queued', 'thinking', 'acting', 'waiting_for_person');
-- outboundd's claim (§3).
CREATE INDEX IF NOT EXISTS sandbox_desktop_runs_thinking_idx ON sandbox_desktop_runs (updated_at)
  WHERE state IN ('queued', 'thinking');
CREATE INDEX IF NOT EXISTS sandbox_desktop_runs_account_idx ON sandbox_desktop_runs (account_id);

-- One model turn of a run (§7): the model's content, its tool calls'
-- results, and per call the session action it ran as. Screenshot bytes in
-- results are cleared when the run ends.
CREATE TABLE IF NOT EXISTS sandbox_desktop_run_steps (
 run_id uuid NOT NULL REFERENCES sandbox_desktop_runs(id) ON DELETE CASCADE,
 n integer NOT NULL CHECK (n BETWEEN 1 AND 100),
 content jsonb NOT NULL CHECK (jsonb_typeof(content) = 'array' AND octet_length(content::text) <= 2097152),
 results jsonb CHECK (results IS NULL OR (jsonb_typeof(results) = 'array' AND octet_length(results::text) <= 8388608)),
 note text NOT NULL DEFAULT '' CHECK (char_length(note) <= 2000),
 ai_request_id text CHECK (ai_request_id IS NULL OR char_length(ai_request_id) BETWEEN 1 AND 128),
 input_tokens bigint NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
 output_tokens bigint NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
 created_at timestamptz NOT NULL DEFAULT now(),
 acted_at timestamptz,
 PRIMARY KEY (run_id, n),
 -- results may be partial while the step waits for a person (§5); acted_at
 -- is set once every tool call has its result.
 CONSTRAINT sandbox_desktop_run_steps_acted_check CHECK (acted_at IS NULL OR results IS NOT NULL)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DROP TABLE IF EXISTS sandbox_desktop_run_steps;
DROP TABLE IF EXISTS sandbox_desktop_runs;
DELETE FROM sandbox_actions WHERE kind = 'desktop_help_status';
ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v16_check;
-- +goose StatementEnd
