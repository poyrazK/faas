-- filename: 20261224215924200_sandbox_filesystem_pause_validate.sql
-- migration-compat: expand
-- ADR-20261224185300: validate the capture checks a filesystem pause needs,
-- then drop the narrower one they replace (check1: every live capture has a
-- memory size), so a disk-only capture can be written. Every row any release
-- wrote passes the wider checks.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_session_captures VALIDATE CONSTRAINT sandbox_session_captures_live_v2_check;
ALTER TABLE sandbox_session_captures VALIDATE CONSTRAINT sandbox_session_captures_disk_only_check;
ALTER TABLE sandbox_session_captures DROP CONSTRAINT IF EXISTS sandbox_session_captures_check1;

-- +goose Down
-- A disk-only capture is used up: its session resumes from its volume.
SET LOCAL lock_timeout = '5s';
UPDATE sandbox_session_captures SET state = 'consumed', consumed_at = now() WHERE disk_only AND state = 'live';
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_session_captures_check1' AND conrelid = 'sandbox_session_captures'::regclass) THEN
        ALTER TABLE sandbox_session_captures ADD CONSTRAINT sandbox_session_captures_check1
            CHECK (state = 'consumed' OR (fc_version <> '' AND mem_bytes > 0));
    END IF;
END
$migration$;
-- +goose StatementEnd
