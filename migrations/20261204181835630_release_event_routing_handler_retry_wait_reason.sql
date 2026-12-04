-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_event_routing_handler_retry_selection_items
    ADD COLUMN IF NOT EXISTS wait_reason text NOT NULL DEFAULT '';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_event_routing_handler_retry_selection_items DROP COLUMN wait_reason;
