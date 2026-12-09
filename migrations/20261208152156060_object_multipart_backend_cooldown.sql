-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout='5s';

-- A cooldown reserves the same slot until the deadline. Older workers also
-- honor that deadline through lease_until.
ALTER TABLE object_multipart_recovery_slots ADD COLUMN IF NOT EXISTS cooldown_until timestamptz;

-- +goose Down
ALTER TABLE object_multipart_recovery_slots DROP COLUMN cooldown_until;
