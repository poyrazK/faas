-- filename: 20261214180902100_sandbox_storage_billing_progress.sql
-- migration-compat: expand
-- ADR-20261122132055 §8 amendment 2: apid delivers each account's paused
-- sandbox storage charge in steps during its UTC month and finishes it at
-- month close, as object storage does (ADR-20261027093220). One row per
-- provider, account, month and mode holds the cumulative charge delivered
-- and at most one pending step; apid writes it with a compare-and-set on
-- version, and meterd reserves live delivered and pending millicents under
-- the overage cap. closed_at marks the month-close step done.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_storage_billing_progress (
    provider             text NOT NULL CHECK (provider <> ''),
    account_id           uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    period_start         timestamptz NOT NULL CHECK (
        period_start = date_trunc('month', period_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
    ),
    mode                 text NOT NULL CHECK (mode IN ('shadow', 'live')),
    delivered_millicents bigint NOT NULL CHECK (delivered_millicents BETWEEN 0 AND 1152921504606846976),
    pending_millicents   bigint NOT NULL CHECK (pending_millicents BETWEEN 0 AND 1152921504606846976),
    pending_fixed        boolean NOT NULL,
    closed_at            timestamptz,
    version              bigint NOT NULL CHECK (version > 0),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, account_id, period_start, mode),
    CHECK (NOT pending_fixed OR pending_millicents > 0),
    CHECK (closed_at IS NULL OR pending_millicents = 0),
    CHECK (delivered_millicents + pending_millicents <= 1152921504606846976)
);
-- +goose StatementEnd
CREATE INDEX IF NOT EXISTS sandbox_storage_billing_progress_account_period_idx
    ON sandbox_storage_billing_progress (account_id, period_start);

-- +goose Down
DROP TABLE IF EXISTS sandbox_storage_billing_progress;
