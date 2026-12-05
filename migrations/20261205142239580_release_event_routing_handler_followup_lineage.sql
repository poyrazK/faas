-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE INDEX IF NOT EXISTS release_event_routing_handler_followup_source_idx
    ON release_event_routing_handler_retry_selection_items(invocation_id, invocation_created_at, replay_generation, position)
    WHERE followup_due_at IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP INDEX release_event_routing_handler_followup_source_idx;
