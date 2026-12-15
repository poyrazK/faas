-- filename: 20261208094833700_sandbox_capture_receipt_expiry.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('idempotency_keys_sandbox_capture_expiry_idx') AND NOT indisvalid
    ) THEN
        DROP INDEX idempotency_keys_sandbox_capture_expiry_idx;
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS idempotency_keys_sandbox_capture_expiry_idx
    ON idempotency_keys (created_at)
    WHERE starts_with(key, 'sandbox workspace capture' || chr(10))
       OR starts_with(key, 'sandbox workspace dispatch' || chr(10))
       OR starts_with(key, 'sandbox workspace completed' || chr(10))
       OR starts_with(key, 'sandbox workspace cancellation' || chr(10));

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS idempotency_keys_sandbox_capture_expiry_idx;
RESET lock_timeout;
