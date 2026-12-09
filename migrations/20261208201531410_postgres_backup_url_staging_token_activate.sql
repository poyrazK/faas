-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_upload_completions DROP CONSTRAINT IF EXISTS object_upload_recovery_lease;

-- +goose Down
SET LOCAL lock_timeout = '5s';

-- Apply the original pairing to new writes. Existing staged reservations
-- can still settle or expire through the prepared-receipt recovery path.
ALTER TABLE object_upload_completions
    ADD CONSTRAINT object_upload_recovery_lease
    CHECK ((recovery_token = '') = (recovery_lease_until IS NULL)) NOT VALID;
