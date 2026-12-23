-- filename: 20261217091500300_customer_margin_checks.sql
-- migration-compat: expand
--
-- +goose Up
-- ADR-20261209093623 amendment 1: apid's hourly margin check. One row per
-- account with a negative_margin_customers rule holds the month it ranked,
-- when, and how many customers lost money; customer_margin_negatives lists
-- them for the alert notice. Each check replaces the account's rows. meterd
-- only reads them.
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS customer_margin_checks (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    period_start timestamptz NOT NULL CHECK (isfinite(period_start)
        AND period_start = date_trunc('month', period_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),
    checked_at timestamptz NOT NULL CHECK (isfinite(checked_at) AND checked_at >= period_start),
    negative_customers integer NOT NULL CHECK (negative_customers >= 0)
);
CREATE TABLE IF NOT EXISTS customer_margin_negatives (
    account_id uuid NOT NULL REFERENCES customer_margin_checks(account_id) ON DELETE CASCADE,
    platform_tenant_id uuid NOT NULL,
    margin_millicents bigint NOT NULL CHECK (margin_millicents < 0),
    cost_millicents bigint NOT NULL CHECK (cost_millicents >= 0),
    revenue_millicents bigint NOT NULL CHECK (revenue_millicents >= 0),
    PRIMARY KEY (account_id, platform_tenant_id),
    FOREIGN KEY (account_id, platform_tenant_id) REFERENCES platform_tenants(account_id, id) ON DELETE CASCADE
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS customer_margin_negatives;
DROP TABLE IF EXISTS customer_margin_checks;
