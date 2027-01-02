-- filename: 20270101222210200_outbound_ai_free_requests_validate.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261231150000 amendment 3: every existing row holds the default 0.
ALTER TABLE outbound_ai_usage_daily VALIDATE CONSTRAINT outbound_ai_usage_daily_free_chk;

-- +goose Down
SELECT 1;
