-- filename: 20261216101030200_product_control_usage_pricing_validate.sql
-- migration-compat: expand
-- ADR-20261216100339: validates product_receipt_usage, added NOT VALID by
-- 20261216101030100, in its own transaction, so the scan holds a lock that never
-- blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE product_control_receipts VALIDATE CONSTRAINT product_receipt_usage;

-- +goose Down
SELECT 1;
