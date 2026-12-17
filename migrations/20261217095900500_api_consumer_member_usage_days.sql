-- filename: 20261217095900500_api_consumer_member_usage_days.sql
-- migration-compat: expand
-- ADR-20261209184216 §5: per-member daily usage inside a team's shared
-- pool, kept 400 days. Attribution only; billing stays per consumer.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS api_consumer_member_usage_days (
    consumer_id    uuid NOT NULL REFERENCES api_consumers(id) ON DELETE CASCADE,
    member_id      uuid NOT NULL REFERENCES api_consumer_members(id) ON DELETE CASCADE,
    day            date NOT NULL,
    account_id     uuid NOT NULL,
    app_id         uuid NOT NULL,
    requests       bigint NOT NULL DEFAULT 0,
    errors         bigint NOT NULL DEFAULT 0,
    billable_units bigint NOT NULL DEFAULT 0,
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (consumer_id, member_id, day),
    CONSTRAINT api_consumer_member_usage_days_counts_chk CHECK (
        requests >= 0 AND errors >= 0 AND errors <= requests AND billable_units >= 0)
);
CREATE INDEX IF NOT EXISTS api_consumer_member_usage_days_member_idx ON api_consumer_member_usage_days (member_id, day);
CREATE INDEX IF NOT EXISTS api_consumer_member_usage_days_day_idx ON api_consumer_member_usage_days (day);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS api_consumer_member_usage_days;
