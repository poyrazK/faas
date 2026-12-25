-- filename: 20261225231614100_sandbox_recording_keys.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261201081510 amendment 1: a recorded session may have an age key of
-- its own. apid makes it at create and stores the private half sealed to the
-- account domain; vmmd is given only the public half (record_recipient) and
-- encrypts each segment to it. sealed says a stored segment is encrypted, so
-- segments stored before this, or by an older vmmd, stay readable.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions
    ADD COLUMN IF NOT EXISTS record_recipient text,
    ADD COLUMN IF NOT EXISTS record_key_sealed bytea;
ALTER TABLE sandbox_browser_recording_segments
    ADD COLUMN IF NOT EXISTS sealed boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN sandbox_sessions.record_recipient IS 'ADR-20261201081510 amendment 1: the public age key vmmd encrypts the session''s recording to; NULL stores it unencrypted. apid writes it at create.';
COMMENT ON COLUMN sandbox_sessions.record_key_sealed IS 'ADR-20261201081510 amendment 1: record_recipient''s private key, sealed to the account domain; only apid opens it, to serve the recording.';
COMMENT ON COLUMN sandbox_browser_recording_segments.sealed IS 'ADR-20261201081510 amendment 1: the stored archive is encrypted to its session''s record_recipient (object storage_key.age); bytes and sha256 stay the archive''s own.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_browser_recording_segments DROP COLUMN IF EXISTS sealed;
ALTER TABLE sandbox_sessions
    DROP COLUMN IF EXISTS record_key_sealed,
    DROP COLUMN IF EXISTS record_recipient;
