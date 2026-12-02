-- filename: 20261202102323100_sandbox_browser_challenges.sql
-- migration-compat: expand

-- +goose Up
-- The foreign key locks accounts briefly.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261202083459 §3: a browser action that ended on a CAPTCHA asks a
-- person to solve it. agentd inserts a row when it records such an action's
-- end, at most one per session per SandboxBrowserChallengeNotifyIntervalSec;
-- meterd claims due rows, emails the account and records the outcome. Only
-- the page's origin is kept, never its path or query. A new table, so older
-- binaries keep working while this lands.
CREATE TABLE IF NOT EXISTS sandbox_browser_challenges (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id   uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    sandbox_id   uuid NOT NULL,
    provider     text NOT NULL CHECK (provider ~ '^[a-z]{1,32}$'),
    page_origin  text NOT NULL CHECK (char_length(page_origin) <= 512),
    state        text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'sent', 'skipped', 'failed')),
    attempts     integer NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 10),
    available_at timestamptz NOT NULL DEFAULT now(),
    lease_until  timestamptz,
    finished_at  timestamptz,
    last_error   text CHECK (last_error IS NULL OR char_length(last_error) <= 256),
    created_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT sandbox_browser_challenges_finished_check CHECK ((state = 'pending') = (finished_at IS NULL))
);
-- +goose StatementEnd
CREATE INDEX IF NOT EXISTS sandbox_browser_challenges_due_idx
    ON sandbox_browser_challenges (available_at) WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS sandbox_browser_challenges_sandbox_idx
    ON sandbox_browser_challenges (sandbox_id, created_at DESC);
CREATE INDEX IF NOT EXISTS sandbox_browser_challenges_account_idx
    ON sandbox_browser_challenges (account_id);
COMMENT ON TABLE sandbox_browser_challenges IS
    'ADR-20261202083459 CAPTCHAs browser sessions reached; agentd inserts, meterd delivers and records the outcome.';

-- +goose Down
DROP TABLE IF EXISTS sandbox_browser_challenges;
