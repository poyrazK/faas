-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Archive staging uses the token before a provider write can be dispatched.
-- Keep the original pairing check until the replacement has been validated.
-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'object_upload_completions'::regclass AND conname = 'object_upload_recovery_lease_v2'
    ) THEN
        ALTER TABLE object_upload_completions ADD CONSTRAINT object_upload_recovery_lease_v2 CHECK (
                (recovery_token = '') = (recovery_lease_until IS NULL)
                OR (write_phase = 'prepared' AND status = 'pending' AND origin = 'gateway' AND route_id IS NULL
                    AND object_key LIKE 'postgres-backups/%.dump' AND recovery_lease_until IS NULL)
            ) NOT VALID;
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_upload_completions DROP CONSTRAINT object_upload_recovery_lease_v2;
