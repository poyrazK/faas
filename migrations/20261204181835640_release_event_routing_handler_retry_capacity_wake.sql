-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_event_routing_handler_retry_selection_items
    ADD COLUMN IF NOT EXISTS capacity_wait_account_id uuid,
    ADD COLUMN IF NOT EXISTS capacity_wait_app_id uuid,
    ADD COLUMN IF NOT EXISTS capacity_wait_subscription_id text,
    ADD COLUMN IF NOT EXISTS capacity_wait_started_at timestamptz;

CREATE INDEX IF NOT EXISTS release_event_routing_handler_retry_consumer_wait_idx
    ON release_event_routing_handler_retry_selection_items
        (capacity_wait_account_id, capacity_wait_app_id, capacity_wait_subscription_id, capacity_wait_started_at, selection_id, position)
    WHERE state='waiting' AND wait_reason='delivery_capacity' AND capacity_wait_started_at IS NOT NULL;

CREATE OR REPLACE FUNCTION wake_release_event_routing_handler_retry_on_slot_release() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    wake_at timestamptz := clock_timestamp();
BEGIN
    -- Skip items held by an admission or cancellation transaction. An item
    -- already due has its own opportunity to run on the next sweep.
    WITH waiting AS (
        SELECT i.selection_id,i.position
        FROM release_event_routing_handler_retry_selection_items i
        WHERE i.state='waiting' AND i.wait_reason='delivery_capacity' AND i.capacity_wait_started_at IS NOT NULL
            AND i.capacity_wait_account_id=OLD.account_id AND i.capacity_wait_app_id=OLD.app_id
            AND i.capacity_wait_subscription_id=OLD.subscription_id AND i.followup_due_at>wake_at
        ORDER BY i.capacity_wait_started_at,i.selection_id,i.position
        LIMIT 1 FOR UPDATE OF i SKIP LOCKED
    )
    UPDATE release_event_routing_handler_retry_selection_items i SET followup_due_at=wake_at
    FROM waiting w WHERE i.selection_id=w.selection_id AND i.position=w.position;

    IF FOUND THEN
        PERFORM pg_notify('release_event_routing_handler_retry_ready', '');
    END IF;
    RETURN NULL;
END;
$$;

CREATE OR REPLACE TRIGGER release_event_routing_handler_retry_slot_settled
    AFTER UPDATE OF live ON event_delivery_slots
    FOR EACH ROW WHEN (OLD.live AND NOT NEW.live)
    EXECUTE FUNCTION wake_release_event_routing_handler_retry_on_slot_release();
CREATE OR REPLACE TRIGGER release_event_routing_handler_retry_slot_deleted
    AFTER DELETE ON event_delivery_slots
    FOR EACH ROW WHEN (OLD.live)
    EXECUTE FUNCTION wake_release_event_routing_handler_retry_on_slot_release();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER release_event_routing_handler_retry_slot_deleted ON event_delivery_slots;
DROP TRIGGER release_event_routing_handler_retry_slot_settled ON event_delivery_slots;
DROP FUNCTION wake_release_event_routing_handler_retry_on_slot_release();
DROP INDEX release_event_routing_handler_retry_consumer_wait_idx;
ALTER TABLE release_event_routing_handler_retry_selection_items
    DROP COLUMN capacity_wait_started_at,
    DROP COLUMN capacity_wait_subscription_id,
    DROP COLUMN capacity_wait_app_id,
    DROP COLUMN capacity_wait_account_id;
-- +goose StatementEnd
