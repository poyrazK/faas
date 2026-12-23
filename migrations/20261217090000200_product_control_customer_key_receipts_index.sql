-- filename: 20261217090000200_product_control_customer_key_receipts_index.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20261216185411: a key's monthly caps count its own runs in a period.
-- A cancelled build can leave an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS product_control_receipts_customer_key;
CREATE INDEX CONCURRENTLY product_control_receipts_customer_key
    ON product_control_receipts (customer_key_id, period)
    WHERE customer_key_id IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS product_control_receipts_customer_key;

RESET lock_timeout;
