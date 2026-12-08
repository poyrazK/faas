-- filename: 20261207182230817_outbound_ai_cost_fraction_validate.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261207081550: every existing row holds the default 0.
ALTER TABLE outbound_ai_usage_daily VALIDATE CONSTRAINT outbound_ai_usage_daily_cost_fraction_check;

-- +goose Down
SELECT 1;
