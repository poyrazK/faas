-- filename: 20261228185438100_sandbox_paused_retention.sql
-- migration-compat: expand

-- ADR-20261227171500: how long a persistent sandbox session stays paused
-- before it ends, in seconds; NULL is its plan's retention. The previous
-- release never writes it, and apid sets none until
-- FAAS_SANDBOX_PAUSED_RETENTION is on. The next migration validates the check.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS paused_retention_sec bigint;
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_sessions_paused_retention_check' AND conrelid = 'sandbox_sessions'::regclass) THEN
        ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_paused_retention_check
            CHECK (paused_retention_sec IS NULL OR (kind = 'persistent' AND paused_retention_sec BETWEEN 3600 AND 3153600000)) NOT VALID;
    END IF;
END
$migration$;
-- +goose StatementEnd
COMMENT ON COLUMN sandbox_sessions.paused_retention_sec IS
    'ADR-20261227171500: seconds a persistent session stays paused before it ends; NULL is the plan''s.';

-- +goose Down
-- The column stays: a session's retention is the customer's choice.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_paused_retention_check;
