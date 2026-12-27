-- filename: 20261227155200200_sandbox_exit_snapshots_validate.sql
-- migration-compat: expand
-- ADR-20261227155200: validate the checks an exit snapshot needs, then drop
-- the narrower disk-only check (pauses alone), so a checkpoint's disk-only
-- capture can be written. Every row any release wrote passes the wider check.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_exit_snapshot_check;
ALTER TABLE sandbox_session_captures VALIDATE CONSTRAINT sandbox_session_captures_disk_only_v2_check;
ALTER TABLE sandbox_session_captures DROP CONSTRAINT IF EXISTS sandbox_session_captures_disk_only_check;

-- +goose Down
-- The narrower check comes back unvalidated: exit snapshots already taken
-- keep their rows, and no new one can be written.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_session_captures_disk_only_check' AND conrelid = 'sandbox_session_captures'::regclass) THEN
        ALTER TABLE sandbox_session_captures ADD CONSTRAINT sandbox_session_captures_disk_only_check
            CHECK (NOT disk_only OR (purpose = 'pause' AND mem_bytes = 0 AND vmstate_bytes = 0 AND NOT has_backing AND delta_base IS NULL)) NOT VALID;
    END IF;
END
$migration$;
-- +goose StatementEnd
