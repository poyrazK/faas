-- filename: 20261208094833600_sandbox_checkout_receipt_expiry.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('idempotency_keys_sandbox_checkout_expiry_idx') AND NOT indisvalid
    ) THEN
        DROP INDEX idempotency_keys_sandbox_checkout_expiry_idx;
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS idempotency_keys_sandbox_checkout_expiry_idx
    ON idempotency_keys (created_at)
    WHERE starts_with(key, 'sandbox checkout root' || chr(10));

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS idempotency_keys_sandbox_checkout_expiry_idx;
RESET lock_timeout;
