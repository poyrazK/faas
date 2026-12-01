-- filename: 20261201184036100_sandbox_sessions_desktop.sql
-- migration-compat: expand
-- ADR-20261124075005 sandbox desktops. The column is nullable with no
-- default, so no row is rewritten and older binaries keep working. Its CHECK
-- is added NOT VALID and validated after, so the table is locked only for
-- the catalog change. Every step is re-runnable.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- §2: a session created with preset desktop records its screen; agentd
-- starts the desktop at that resolution. Amendment 2: a desktop boots the
-- shared desktop base, so nothing else is recorded.
ALTER TABLE sandbox_sessions
    ADD COLUMN IF NOT EXISTS desktop_resolution text;
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_sessions_desktop_resolution_check' AND conrelid = 'sandbox_sessions'::regclass) THEN
        ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_desktop_resolution_check
            CHECK (desktop_resolution IS NULL OR desktop_resolution ~ '^[1-9][0-9]{2,3}x[1-9][0-9]{2,3}$') NOT VALID;
    END IF;
END
$migration$;
-- +goose StatementEnd
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_desktop_resolution_check;
COMMENT ON COLUMN sandbox_sessions.desktop_resolution IS
    'ADR-20261124075005: a desktop session''s screen as WIDTHxHEIGHT; agentd starts gregale-desktop at it. NULL: not a desktop.';

-- +goose Down
SET lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_desktop_resolution_check;
ALTER TABLE sandbox_sessions
    DROP COLUMN IF EXISTS desktop_resolution;
