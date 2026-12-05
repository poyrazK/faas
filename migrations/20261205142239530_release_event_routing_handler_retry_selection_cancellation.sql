-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_event_routing_handler_retry_selections
    ADD COLUMN IF NOT EXISTS cancelled_at timestamptz,
    ADD COLUMN IF NOT EXISTS cancelled_by_account_id uuid;

ALTER TABLE release_event_routing_handler_retry_selection_items
    ADD COLUMN IF NOT EXISTS cancelled_by_operator boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_event_routing_handler_retry_selection_items
    DROP COLUMN cancelled_by_operator;

ALTER TABLE release_event_routing_handler_retry_selections
    DROP COLUMN cancelled_by_account_id,
    DROP COLUMN cancelled_at;
