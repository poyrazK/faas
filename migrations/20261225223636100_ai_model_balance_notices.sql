-- filename: 20261225223636100_ai_model_balance_notices.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261223123851 amendment 1: meterd emails an account whose allowance
-- and credit for Gregale-supplied models run low. It keeps what it last saw
-- here rather than on ai_model_wallets, so a check never waits for, or holds
-- up, the settlement of a call. full_millicents is what the account had when
-- money last came in. added and refunded are the account's ledger totals, so
-- a check sees each entry once whenever it commits. level_millicents is what
-- was left when the level was reached: a retried email must not change.
-- mail_after is when meterd may next try to send it (null: nothing to send).
CREATE TABLE IF NOT EXISTS ai_model_balance_notices (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    allowance_month date NOT NULL,
    full_millicents bigint NOT NULL CHECK (full_millicents >= 0),
    available_millicents bigint NOT NULL CHECK (available_millicents >= 0),
    added_millicents bigint NOT NULL CHECK (added_millicents >= 0),
    refunded_millicents bigint NOT NULL CHECK (refunded_millicents >= 0),
    level text NOT NULL CHECK (level IN ('ok', 'low', 'out')),
    level_millicents bigint NOT NULL CHECK (level_millicents >= 0),
    filled_at timestamptz NOT NULL,
    mail_after timestamptz,
    updated_at timestamptz NOT NULL
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS ai_model_balance_notices;
