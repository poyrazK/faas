-- filename: 20261203101757100_sandbox_browser_challenge_channels.sql
-- migration-compat: expand

-- +goose Up
-- The foreign keys lock accounts and notification_channels briefly, and the
-- new column sandbox_browser_challenges.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261202083459 §3: the notification channels an account binds to its
-- sandbox browsers' CAPTCHA alerts. apid is the only writer; meterd reads
-- them and sends each challenge to them once, beside the email. Deleting a
-- channel drops its binding.
CREATE TABLE IF NOT EXISTS sandbox_browser_challenge_channels (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    channel_id uuid NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, channel_id)
);
-- +goose StatementEnd
CREATE INDEX IF NOT EXISTS sandbox_browser_challenge_channels_channel_idx
    ON sandbox_browser_challenge_channels (channel_id);
COMMENT ON TABLE sandbox_browser_challenge_channels IS
    'ADR-20261202083459 notification channels that get sandbox browser CAPTCHA alerts; apid is the only writer.';
-- When meterd sent the challenge to its channels, so an email retry does not
-- send it to them again, and whether one of them took it. NULL and false on
-- rows older binaries wrote.
ALTER TABLE sandbox_browser_challenges ADD COLUMN IF NOT EXISTS channels_notified_at timestamptz;
ALTER TABLE sandbox_browser_challenges ADD COLUMN IF NOT EXISTS channels_delivered boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE sandbox_browser_challenges DROP COLUMN IF EXISTS channels_delivered;
ALTER TABLE sandbox_browser_challenges DROP COLUMN IF EXISTS channels_notified_at;
DROP TABLE IF EXISTS sandbox_browser_challenge_channels;
