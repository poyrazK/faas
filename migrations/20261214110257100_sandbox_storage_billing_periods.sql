-- filename: 20261214110257100_sandbox_storage_billing_periods.sql
-- migration-compat: expand
-- ADR-20261122132055 §8 amendment 2: apid closes each UTC month of paused
-- sandbox storage into one immutable record per account. The rate and the
-- plan allowance it removed are copied into the row, so a later price change
-- cannot rewrite a closed month.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_storage_billing_periods (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    period_start timestamptz NOT NULL CHECK (
        period_start = date_trunc('month', period_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
    ),
    period_end timestamptz NOT NULL CHECK (period_end = period_start + interval '1 month'),
    stored_byte_hours bigint NOT NULL CHECK (stored_byte_hours >= 0),
    included_byte_hours bigint NOT NULL CHECK (included_byte_hours >= 0),
    millicents_per_gib_month bigint NOT NULL CHECK (millicents_per_gib_month >= 0),
    storage_millicents bigint NOT NULL CHECK (storage_millicents >= 0),
    finalized_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, period_start)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS sandbox_storage_billing_periods;
-- +goose StatementEnd
