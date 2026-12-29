-- filename: 20261229164000100_sandbox_desktop_run_input_files_batches.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261215080439 amendment 9: input_files are the names of the files a
-- one-call desktop run's desktop starts with, as its model is told of them.
-- Amendment 10: kind says what a batch or schedule starts, a browser run or a
-- desktop run. An older apid claims a row of either kind, so desktop ones are
-- only written once every apid has this release. The CHECKs are NOT VALID; the
-- next migration validates them.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS input_files jsonb;
ALTER TABLE sandbox_browser_run_schedules ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'browser';
ALTER TABLE sandbox_browser_run_batches ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'browser';
-- +goose StatementBegin
DO $kinds$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_desktop_runs'::regclass AND conname = 'sandbox_desktop_runs_input_files_check') THEN
    ALTER TABLE sandbox_desktop_runs ADD CONSTRAINT sandbox_desktop_runs_input_files_check
      CHECK (input_files IS NULL OR (jsonb_typeof(input_files) = 'array' AND octet_length(input_files::text) <= 131072)) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_browser_run_schedules'::regclass AND conname = 'sandbox_browser_run_schedules_kind_check') THEN
    ALTER TABLE sandbox_browser_run_schedules ADD CONSTRAINT sandbox_browser_run_schedules_kind_check
      CHECK (kind IN ('browser', 'desktop')) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_browser_run_batches'::regclass AND conname = 'sandbox_browser_run_batches_kind_check') THEN
    ALTER TABLE sandbox_browser_run_batches ADD CONSTRAINT sandbox_browser_run_batches_kind_check
      CHECK (kind IN ('browser', 'desktop')) NOT VALID;
  END IF;
END
$kinds$;
-- +goose StatementEnd

-- +goose Down
-- Without kind a desktop batch or schedule would start as a browser run.
SET LOCAL lock_timeout = '5s';
DELETE FROM sandbox_browser_run_batches WHERE kind <> 'browser';
DELETE FROM sandbox_browser_run_schedules WHERE kind <> 'browser';
ALTER TABLE sandbox_browser_run_batches DROP CONSTRAINT IF EXISTS sandbox_browser_run_batches_kind_check;
ALTER TABLE sandbox_browser_run_schedules DROP CONSTRAINT IF EXISTS sandbox_browser_run_schedules_kind_check;
ALTER TABLE sandbox_desktop_runs DROP CONSTRAINT IF EXISTS sandbox_desktop_runs_input_files_check;
ALTER TABLE sandbox_browser_run_batches DROP COLUMN IF EXISTS kind;
ALTER TABLE sandbox_browser_run_schedules DROP COLUMN IF EXISTS kind;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS input_files;
