-- filename: 20261215085106300_ai_customer_limits_validate.sql
-- migration-compat: expand
-- ADR-20261212122309 slice 4: validates the customer-limit CHECK
-- 20261215085106200 added NOT VALID, in its own transaction, so the scan
-- holds a lock that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE outbound_integrations VALIDATE CONSTRAINT outbound_integrations_ai_customer_limits_chk;

-- +goose Down
-- Nothing: an unvalidated CHECK still checks new rows, and
-- 20261215085106200's down drops it.
SELECT 1;
