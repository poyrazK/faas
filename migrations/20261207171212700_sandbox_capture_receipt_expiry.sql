-- +goose NO TRANSACTION
-- +goose Up
CREATE INDEX CONCURRENTLY IF NOT EXISTS idempotency_keys_sandbox_capture_expiry_idx
    ON idempotency_keys (created_at)
    WHERE starts_with(key, 'sandbox workspace capture' || chr(10))
       OR starts_with(key, 'sandbox workspace dispatch' || chr(10))
       OR starts_with(key, 'sandbox workspace completed' || chr(10))
       OR starts_with(key, 'sandbox workspace cancellation' || chr(10));

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS idempotency_keys_sandbox_capture_expiry_idx;
