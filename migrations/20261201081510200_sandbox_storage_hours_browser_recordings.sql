-- filename: 20261201081510200_sandbox_storage_hours_browser_recordings.sql
-- migration-compat: expand
-- ADR-20261201081510 §4: the hourly storage meter also records each
-- account's stored browser recording bytes. The previous release's sweep
-- inserts without the column and records 0, which the default keeps valid.
-- The CHECK is validated by a later migration.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_storage_hours
  ADD COLUMN IF NOT EXISTS browser_recording_bytes bigint NOT NULL DEFAULT 0;
-- +goose StatementBegin
DO $meter$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_storage_hours'::regclass
                 AND conname = 'sandbox_storage_hours_browser_recording_bytes_check') THEN
    ALTER TABLE sandbox_storage_hours
      ADD CONSTRAINT sandbox_storage_hours_browser_recording_bytes_check CHECK (browser_recording_bytes >= 0) NOT VALID;
  END IF;
END
$meter$;
-- +goose StatementEnd

-- +goose Down
ALTER TABLE sandbox_storage_hours DROP CONSTRAINT IF EXISTS sandbox_storage_hours_browser_recording_bytes_check;
ALTER TABLE sandbox_storage_hours DROP COLUMN IF EXISTS browser_recording_bytes;
