-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_event_routing_retry_batches
    ADD COLUMN IF NOT EXISTS cancelled_at timestamptz,
    ADD COLUMN IF NOT EXISTS cancelled_by_account_id uuid;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_event_routing_retry_batches
    DROP COLUMN cancelled_by_account_id,
    DROP COLUMN cancelled_at;
