-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_event_routing_watches ADD COLUMN healthy_checked_at timestamptz;
ALTER TABLE release_event_routing_incidents ADD COLUMN last_healthy_at timestamptz;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_event_routing_incidents DROP COLUMN last_healthy_at;
ALTER TABLE release_event_routing_watches DROP COLUMN healthy_checked_at;
