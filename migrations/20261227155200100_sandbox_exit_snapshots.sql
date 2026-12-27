-- filename: 20261227155200100_sandbox_exit_snapshots.sql
-- migration-compat: expand
-- ADR-20261227155200: an ephemeral session may save its disk as a checkpoint
-- when it ends. exit_snapshot is the request, exit_checkpoint_id or
-- exit_snapshot_error the result. An exit snapshot expires (expires_at); a
-- checkpoint a customer made does not. A disk-only capture may now be a
-- checkpoint's. The previous release writes none of these; the next migration
-- validates the wider check and drops the one it replaces.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions
    ADD COLUMN IF NOT EXISTS exit_snapshot boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS exit_checkpoint_id uuid,
    ADD COLUMN IF NOT EXISTS exit_snapshot_error text;
ALTER TABLE sandbox_checkpoints ADD COLUMN IF NOT EXISTS expires_at timestamptz;
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_sessions_exit_snapshot_check' AND conrelid = 'sandbox_sessions'::regclass) THEN
        ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_exit_snapshot_check
            CHECK ((exit_snapshot OR (exit_checkpoint_id IS NULL AND exit_snapshot_error IS NULL))
                AND (exit_checkpoint_id IS NULL OR exit_snapshot_error IS NULL)
                AND (exit_snapshot_error IS NULL OR char_length(exit_snapshot_error) BETWEEN 1 AND 64)) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_session_captures_disk_only_v2_check' AND conrelid = 'sandbox_session_captures'::regclass) THEN
        ALTER TABLE sandbox_session_captures ADD CONSTRAINT sandbox_session_captures_disk_only_v2_check
            CHECK (NOT disk_only OR (purpose IN ('pause', 'checkpoint') AND mem_bytes = 0 AND vmstate_bytes = 0 AND NOT has_backing AND delta_base IS NULL)) NOT VALID;
    END IF;
END
$migration$;
-- +goose StatementEnd
COMMENT ON COLUMN sandbox_sessions.exit_snapshot IS
    'ADR-20261227155200: save the session''s disk as a checkpoint when it ends.';
COMMENT ON COLUMN sandbox_checkpoints.expires_at IS
    'ADR-20261227155200: when an exit snapshot is deleted; NULL for a checkpoint a customer made.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_session_captures DROP CONSTRAINT IF EXISTS sandbox_session_captures_disk_only_v2_check;
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_exit_snapshot_check;
ALTER TABLE sandbox_checkpoints DROP COLUMN IF EXISTS expires_at;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS exit_snapshot_error;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS exit_checkpoint_id;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS exit_snapshot;
