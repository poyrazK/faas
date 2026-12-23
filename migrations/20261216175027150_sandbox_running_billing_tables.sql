-- filename: 20261216175027150_sandbox_running_billing_tables.sql
-- migration-compat: expand
--
-- ADR-20261214155209 amendment 1: the billing sweep's per-session cursor and
-- the shadow month. Separate from 20261216175027100 so neither transaction
-- locks more than three existing tables.

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- What each session's measured use has already been metered: the cursor the
-- billing sweep advances under every mode, so use measured while the mode
-- was off or shadow is never billed later. shadow_mb_ms and billed_mb_ms
-- split what it metered by the mode in effect.
CREATE TABLE IF NOT EXISTS sandbox_session_billing (
    sandbox_id    uuid PRIMARY KEY REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    account_id    uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    metered_mb_ms bigint NOT NULL DEFAULT 0 CHECK (metered_mb_ms >= 0),
    shadow_mb_ms  bigint NOT NULL DEFAULT 0 CHECK (shadow_mb_ms >= 0),
    billed_mb_ms  bigint NOT NULL DEFAULT 0 CHECK (billed_mb_ms >= 0),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CHECK (shadow_mb_ms + billed_mb_ms <= metered_mb_ms)
);
COMMENT ON TABLE sandbox_session_billing IS
    'ADR-20261214155209 amendment 1: billable sandbox use already metered per session, split by the billing mode it was metered under; apid is the only writer.';

-- What shadow mode would have billed, per account and UTC month, for
-- statements' "would have been billed" line.
CREATE TABLE IF NOT EXISTS sandbox_running_shadow_usage (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    month      date NOT NULL CHECK (month = date_trunc('month', month)::date),
    mb_seconds bigint NOT NULL DEFAULT 0 CHECK (mb_seconds >= 0),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, month)
);
COMMENT ON TABLE sandbox_running_shadow_usage IS
    'ADR-20261214155209 amendment 1: billable sandbox MB-seconds metered while sandbox_running_billing_mode was shadow; never billed. apid is the only writer.';


-- Sessions already measured start metered at their current use, so a session
-- paused before this release is never billed for its past use when it
-- resumes (whole MB-seconds; the remainder is metered with its next use).
INSERT INTO sandbox_session_billing (sandbox_id, account_id, metered_mb_ms)
SELECT sandbox_id, account_id, (billable_mb_ms / 1000) * 1000 FROM sandbox_session_usage
ON CONFLICT (sandbox_id) DO NOTHING;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_running_shadow_usage;
DROP TABLE IF EXISTS sandbox_session_billing;
