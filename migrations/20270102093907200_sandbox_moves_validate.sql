-- filename: 20270102093907200_sandbox_moves_validate.sql
-- migration-compat: expand

-- ADR-20270101161500: validate the wider paused check, then drop the
-- narrower one it replaces, so a moving ephemeral session can be written.
-- Every row any release wrote passes the wider check.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_paused_v2_check;
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_paused_check;

-- +goose Down
-- A session still on its way ends: the previous release cannot pause it.
SET LOCAL lock_timeout = '5s';
UPDATE sandbox_sessions SET state = 'failed', outcome_code = 'node_evacuated', closed_at = now(), updated_at = now()
 WHERE state = 'paused' AND kind <> 'persistent';
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_sessions_paused_check' AND conrelid = 'sandbox_sessions'::regclass) THEN
        ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_paused_check
            CHECK ((state = 'paused') <= (paused_at IS NOT NULL AND kind = 'persistent'));
    END IF;
END
$migration$;
-- +goose StatementEnd
