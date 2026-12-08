-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Archive staging uses the token before a provider write can be dispatched.
-- Existing rows already satisfy the original, stricter pairing check.
ALTER TABLE object_upload_completions
    DROP CONSTRAINT object_upload_recovery_lease,
    ADD CONSTRAINT object_upload_recovery_lease CHECK (
        (recovery_token = '') = (recovery_lease_until IS NULL)
        OR (write_phase = 'prepared' AND status = 'pending' AND origin = 'gateway' AND route_id IS NULL
            AND object_key LIKE 'postgres-backups/%.dump' AND recovery_lease_until IS NULL)
    ) NOT VALID;

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_upload_completions DROP CONSTRAINT object_upload_recovery_lease;
UPDATE object_upload_completions
SET recovery_token = ''
WHERE write_phase = 'prepared' AND recovery_token <> '' AND recovery_lease_until IS NULL;
ALTER TABLE object_upload_completions
    ADD CONSTRAINT object_upload_recovery_lease
    CHECK ((recovery_token = '') = (recovery_lease_until IS NULL)) NOT VALID;
