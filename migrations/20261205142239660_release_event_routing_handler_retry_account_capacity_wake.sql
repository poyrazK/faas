-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE FUNCTION wake_release_event_routing_handler_retry_on_slot_release() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    wake_at timestamptz := clock_timestamp();
BEGIN
    -- Skip items held by an admission or cancellation transaction. An item
    -- already due has its own opportunity to run on the next sweep.
    -- Match the account first, then any narrower app or consumer key.
    WITH waiting AS (
        SELECT i.selection_id,i.position
        FROM release_event_routing_handler_retry_selection_items i
        WHERE i.state='waiting' AND i.wait_reason='delivery_capacity' AND i.capacity_wait_started_at IS NOT NULL
            AND i.capacity_wait_account_id=OLD.account_id
            AND (i.capacity_wait_app_id IS NULL OR (
                i.capacity_wait_app_id=OLD.app_id
                AND (i.capacity_wait_subscription_id IS NULL OR i.capacity_wait_subscription_id=OLD.subscription_id)
            ))
            AND i.followup_due_at>wake_at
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

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE FUNCTION wake_release_event_routing_handler_retry_on_slot_release() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    wake_at timestamptz := clock_timestamp();
BEGIN
    -- Skip items held by an admission or cancellation transaction. An item
    -- already due has its own opportunity to run on the next sweep.
    -- A wait keyed to the app alone can use a slot from any of its consumers.
    WITH waiting AS (
        SELECT i.selection_id,i.position
        FROM release_event_routing_handler_retry_selection_items i
        WHERE i.state='waiting' AND i.wait_reason='delivery_capacity' AND i.capacity_wait_started_at IS NOT NULL
            AND i.capacity_wait_account_id=OLD.account_id AND i.capacity_wait_app_id=OLD.app_id
            AND (i.capacity_wait_subscription_id IS NULL OR i.capacity_wait_subscription_id=OLD.subscription_id)
            AND i.followup_due_at>wake_at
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

-- +goose StatementEnd
