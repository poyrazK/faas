-- filename: 20261217090000150_product_control_customer_key_receipts.sql
-- migration-compat: expand
--
-- +goose Up
-- ADR-20261216185411: a receipt names the customer API key that started its
-- run. The column is nullable with no default, so adding it rewrites nothing.
SET LOCAL lock_timeout = '5s';
ALTER TABLE product_control_receipts ADD COLUMN IF NOT EXISTS customer_key_id uuid;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE product_control_receipts DROP COLUMN IF EXISTS customer_key_id;
