-- filename: 20261229094248200_sandbox_volume_uploads_validate.sql
-- migration-compat: expand
-- ADR-20261228053000: validates the reasons check of 20261229094248100 and
-- drops the one it replaces.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_named_volume_versions VALIDATE CONSTRAINT sandbox_named_volume_versions_reason_v2_chk;
ALTER TABLE sandbox_named_volume_versions DROP CONSTRAINT IF EXISTS sandbox_named_volume_versions_reason_check;

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_named_volume_versions'::regclass AND conname = 'sandbox_named_volume_versions_reason_check') THEN
        ALTER TABLE sandbox_named_volume_versions ADD CONSTRAINT sandbox_named_volume_versions_reason_check
            CHECK (reason IN ('periodic', 'pause', 'end', 'requested', 'copy')) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
