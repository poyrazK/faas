-- filename: 20270101150000100_sandbox_moves.sql
-- migration-compat: expand

-- ADR-20270101150000: an ephemeral sandbox session moving to another node is
-- paused for as long as its resume takes. Paused, it always asks for that
-- resume, so none is ever left paused. The previous release pauses only
-- persistent sessions, which this check accepts as before. The next
-- migration validates it and drops the narrower one.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_sessions_paused_v2_check' AND conrelid = 'sandbox_sessions'::regclass) THEN
        ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_paused_v2_check
            CHECK ((state = 'paused') <= (paused_at IS NOT NULL AND (kind = 'persistent' OR resume_requested_at IS NOT NULL))) NOT VALID;
    END IF;
END
$migration$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_paused_v2_check;
