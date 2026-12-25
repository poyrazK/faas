-- filename: 20261225074326777_sandbox_profile_expiry_notice.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261128180713 §2 amendment 1: agentd warns before it deletes a
-- browser or desktop profile nobody uses. expiry_notice_at starts the
-- notice period; it counts only while the profile stays unused.
-- expiry_mail_after is when meterd may next try to email that notice (null:
-- nothing to send), and expiry_mailed_at the last email that named it.
-- An older agentd ignores all three.
ALTER TABLE sandbox_browser_profiles
    ADD COLUMN IF NOT EXISTS expiry_notice_at timestamptz,
    ADD COLUMN IF NOT EXISTS expiry_mail_after timestamptz,
    ADD COLUMN IF NOT EXISTS expiry_mailed_at timestamptz;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_browser_profiles
    DROP COLUMN IF EXISTS expiry_mailed_at,
    DROP COLUMN IF EXISTS expiry_mail_after,
    DROP COLUMN IF EXISTS expiry_notice_at;
