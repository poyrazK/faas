-- filename: 20261225191500100_sandbox_filesystem_pause.sql
-- migration-compat: expand
-- ADR-20261224185300: a filesystem pause. pause_disk_only is the mode of the
-- pause apid asked for; disk_only marks a capture that holds the session's
-- private drive alone, so it has no memory, vmstate or backing object and
-- its sizes are zero. The previous release never writes either column, and
-- apid asks for no filesystem pause until FAAS_SANDBOX_FILESYSTEM_PAUSE is
-- on, after every daemon reads them. The next migration validates the checks
-- and drops the one that asks every live capture for a memory size.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS pause_disk_only boolean NOT NULL DEFAULT false;
ALTER TABLE sandbox_session_captures ADD COLUMN IF NOT EXISTS disk_only boolean NOT NULL DEFAULT false;
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_session_captures_live_v2_check' AND conrelid = 'sandbox_session_captures'::regclass) THEN
        ALTER TABLE sandbox_session_captures ADD CONSTRAINT sandbox_session_captures_live_v2_check
            CHECK (state = 'consumed' OR (fc_version <> '' AND (disk_only OR mem_bytes > 0))) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_session_captures_disk_only_check' AND conrelid = 'sandbox_session_captures'::regclass) THEN
        ALTER TABLE sandbox_session_captures ADD CONSTRAINT sandbox_session_captures_disk_only_check
            CHECK (NOT disk_only OR (purpose = 'pause' AND mem_bytes = 0 AND vmstate_bytes = 0 AND NOT has_backing AND delta_base IS NULL)) NOT VALID;
    END IF;
END
$migration$;
-- +goose StatementEnd
COMMENT ON COLUMN sandbox_sessions.pause_disk_only IS
    'ADR-20261224185300: the requested pause keeps the disk alone; read only while pause_requested_at is set.';
COMMENT ON COLUMN sandbox_session_captures.disk_only IS
    'ADR-20261224185300: the capture holds the private drive alone; a resume boots it cold.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_session_captures DROP CONSTRAINT IF EXISTS sandbox_session_captures_disk_only_check;
ALTER TABLE sandbox_session_captures DROP CONSTRAINT IF EXISTS sandbox_session_captures_live_v2_check;
ALTER TABLE sandbox_session_captures DROP COLUMN IF EXISTS disk_only;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS pause_disk_only;
