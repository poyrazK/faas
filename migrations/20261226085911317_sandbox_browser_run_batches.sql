-- filename: 20261226085911317_sandbox_browser_run_batches.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261226110000: one-call browser runs started from a list of inputs (a
-- batch) or by a cron schedule, which starts a batch of one. apid writes every
-- row and starts the runs. An item that started points at its session and run;
-- the run keeps its own state. next_at is set while a batch has items waiting
-- and is also its worker's lease. key_id is the API key that asked, whose
-- budget and caps the runs count against, NULL for a sign-in.
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_browser_run_schedules (
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 name text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9_-]{0,62}$'),
 cron text NOT NULL CHECK (char_length(cron) BETWEEN 1 AND 128),
 timezone text NOT NULL CHECK (char_length(timezone) BETWEEN 1 AND 100),
 paused boolean NOT NULL DEFAULT false,
 request jsonb NOT NULL CHECK (jsonb_typeof(request) = 'object' AND octet_length(request::text) <= 262144),
 key_account_id uuid,
 key_id uuid,
 next_at timestamptz,
 try_at timestamptz,
 last_error text NOT NULL DEFAULT '' CHECK (char_length(last_error) <= 200),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (account_id, name),
 CONSTRAINT sandbox_browser_run_schedules_key_check CHECK ((key_id IS NULL) = (key_account_id IS NULL)),
 CONSTRAINT sandbox_browser_run_schedules_next_check CHECK ((next_at IS NULL) = paused AND (try_at IS NULL) = paused)
);
CREATE INDEX IF NOT EXISTS sandbox_browser_run_schedules_due_idx ON sandbox_browser_run_schedules (try_at) WHERE try_at IS NOT NULL;
COMMENT ON TABLE sandbox_browser_run_schedules IS
 'ADR-20261226110000 browser runs started by cron; apid owns every column.';
CREATE TABLE IF NOT EXISTS sandbox_browser_run_batches (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 schedule text NOT NULL DEFAULT '' CHECK (char_length(schedule) <= 63),
 request jsonb NOT NULL CHECK (jsonb_typeof(request) = 'object' AND octet_length(request::text) <= 262144),
 key_account_id uuid,
 key_id uuid,
 next_at timestamptz DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(),
 cancelled_at timestamptz,
 CONSTRAINT sandbox_browser_run_batches_key_check CHECK ((key_id IS NULL) = (key_account_id IS NULL))
);
CREATE INDEX IF NOT EXISTS sandbox_browser_run_batches_due_idx ON sandbox_browser_run_batches (next_at) WHERE next_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS sandbox_browser_run_batches_account_idx ON sandbox_browser_run_batches (account_id, created_at DESC);
CREATE INDEX IF NOT EXISTS sandbox_browser_run_batches_created_idx ON sandbox_browser_run_batches (created_at);
COMMENT ON TABLE sandbox_browser_run_batches IS
 'ADR-20261226110000 browser runs started from a list of inputs or by a schedule; apid owns every column.';
CREATE TABLE IF NOT EXISTS sandbox_browser_run_batch_items (
 batch_id uuid NOT NULL REFERENCES sandbox_browser_run_batches(id) ON DELETE CASCADE,
 n integer NOT NULL CHECK (n > 0),
 inputs jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(inputs) = 'object'),
 state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'started', 'failed', 'cancelled')),
 session_id uuid,
 run_id uuid,
 error_code text NOT NULL DEFAULT '',
 error_detail text NOT NULL DEFAULT '' CHECK (char_length(error_detail) <= 2000),
 PRIMARY KEY (batch_id, n),
 CONSTRAINT sandbox_browser_run_batch_items_run_check CHECK ((state = 'started') = (run_id IS NOT NULL) AND (state = 'started') = (session_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS sandbox_browser_run_batch_items_waiting_idx ON sandbox_browser_run_batch_items (batch_id, n) WHERE state = 'waiting';
COMMENT ON TABLE sandbox_browser_run_batch_items IS
 'ADR-20261226110000 one browser run of a batch; its result is on the run.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_browser_run_batch_items;
DROP TABLE IF EXISTS sandbox_browser_run_batches;
DROP TABLE IF EXISTS sandbox_browser_run_schedules;
