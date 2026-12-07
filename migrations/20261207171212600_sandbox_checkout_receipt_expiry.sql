-- +goose NO TRANSACTION
-- +goose Up
CREATE INDEX CONCURRENTLY IF NOT EXISTS idempotency_keys_sandbox_checkout_expiry_idx
    ON idempotency_keys (created_at)
    WHERE starts_with(key, 'sandbox checkout root' || chr(10));

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS idempotency_keys_sandbox_checkout_expiry_idx;
