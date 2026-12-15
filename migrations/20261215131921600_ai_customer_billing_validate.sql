-- filename: 20261215131921600_ai_customer_billing_validate.sql
-- migration-compat: expand
-- ADR-20261212122309 slice 6: validates the markup CHECK 20261215131921500
-- added NOT VALID, in its own transaction, so the scan holds a lock that
-- never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE platform_tenant_rate_cards VALIDATE CONSTRAINT platform_tenant_rate_cards_ai_markup_chk;

-- +goose Down
-- Nothing: an unvalidated CHECK still checks new rows, and
-- 20261215131921500's down drops it.
SELECT 1;
