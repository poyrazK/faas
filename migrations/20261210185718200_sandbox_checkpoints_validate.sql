-- migration-compat: expand
-- ADR-20261209094558 §1: validate the wider capture purpose and volume
-- checks, then drop the narrower ones they replace, so a capture of purpose
-- 'checkpoint' and an ephemeral session from a checkpoint with a volume can
-- be written. Every row any release wrote passes the wider checks.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_session_captures VALIDATE CONSTRAINT sandbox_session_captures_purpose_v2_check;
ALTER TABLE sandbox_session_captures DROP CONSTRAINT IF EXISTS sandbox_session_captures_purpose_check;
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_volume_gb_v3_check;
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_volume_gb_v2_check;

-- +goose Down
DELETE FROM sandbox_session_captures WHERE purpose = 'checkpoint';
UPDATE sandbox_sessions SET volume_gb = NULL WHERE kind <> 'persistent' AND forked_from IS NULL AND volume_gb IS NOT NULL;
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_session_captures_purpose_check' AND conrelid = 'sandbox_session_captures'::regclass) THEN
        ALTER TABLE sandbox_session_captures ADD CONSTRAINT sandbox_session_captures_purpose_check CHECK (purpose IN ('pause', 'fork'));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_sessions_volume_gb_v2_check' AND conrelid = 'sandbox_sessions'::regclass) THEN
        ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_volume_gb_v2_check
            CHECK (volume_gb IS NULL OR ((kind = 'persistent' OR forked_from IS NOT NULL) AND volume_gb BETWEEN 1 AND 1024));
    END IF;
END
$migration$;
-- +goose StatementEnd
