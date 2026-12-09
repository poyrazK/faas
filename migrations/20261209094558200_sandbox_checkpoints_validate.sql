-- migration-compat: expand
-- ADR-20261209094558 §1: validate the wider capture purpose check, then drop
-- the narrower one it replaces, so a capture of purpose 'checkpoint' can be
-- written. Every row any release wrote passes the wider check.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_session_captures VALIDATE CONSTRAINT sandbox_session_captures_purpose_v2_check;
ALTER TABLE sandbox_session_captures DROP CONSTRAINT IF EXISTS sandbox_session_captures_purpose_check;

-- +goose Down
DELETE FROM sandbox_session_captures WHERE purpose = 'checkpoint';
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_session_captures_purpose_check' AND conrelid = 'sandbox_session_captures'::regclass) THEN
        ALTER TABLE sandbox_session_captures ADD CONSTRAINT sandbox_session_captures_purpose_check CHECK (purpose IN ('pause', 'fork'));
    END IF;
END
$migration$;
-- +goose StatementEnd
