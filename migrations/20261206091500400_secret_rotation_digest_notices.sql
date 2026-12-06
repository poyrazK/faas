-- filename: 20261206091500400_secret_rotation_digest_notices.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261205144951 §5: one row per weekly secret rotation digest mailed,
-- by the account that owns the secrets, the account it went to and the
-- Monday of its ISO week. apid inserts it in the transaction that queues the
-- email, so a recipient gets at most one digest per owner and week.
CREATE TABLE IF NOT EXISTS secret_rotation_digest_notices (
    owner_account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    recipient_account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    week_start date NOT NULL CHECK (extract(isodow FROM week_start) = 1),
    mailed_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(mailed_at)),
    PRIMARY KEY (owner_account_id, recipient_account_id, week_start)
);
CREATE INDEX IF NOT EXISTS secret_rotation_digest_notices_recipient_idx
    ON secret_rotation_digest_notices (recipient_account_id);
COMMENT ON TABLE secret_rotation_digest_notices IS 'Weekly secret rotation digests mailed, one per owner, recipient and ISO week; written only by apid.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS secret_rotation_digest_notices;
