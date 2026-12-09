-- filename: 20261129160000200_sandbox_saved_templates_validate.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261129160000: validate the saved-template checks, then drop the
-- narrower capture purpose check the new one replaces, so a capture of
-- purpose 'template' can be written. Every row any release wrote passes the
-- wider checks.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_templates VALIDATE CONSTRAINT sandbox_templates_source_check;
ALTER TABLE sandbox_templates VALIDATE CONSTRAINT sandbox_templates_state_check;
ALTER TABLE sandbox_session_captures VALIDATE CONSTRAINT sandbox_session_captures_purpose_v2_check;
ALTER TABLE sandbox_session_captures DROP CONSTRAINT IF EXISTS sandbox_session_captures_purpose_check;

-- +goose Down
DELETE FROM sandbox_session_captures WHERE purpose = 'template';
-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'sandbox_session_captures_purpose_check' AND conrelid = 'sandbox_session_captures'::regclass) THEN
        ALTER TABLE sandbox_session_captures ADD CONSTRAINT sandbox_session_captures_purpose_check CHECK (purpose IN ('pause', 'fork'));
    END IF;
END
$migration$;
-- +goose StatementEnd
