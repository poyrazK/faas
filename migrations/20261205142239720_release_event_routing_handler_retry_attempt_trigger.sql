-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

-- Tie the trigger to the deadline so an older worker's reschedule cannot
-- carry it into a later scheduled attempt.
ALTER TABLE release_event_routing_handler_retry_selection_items
    ADD COLUMN IF NOT EXISTS pending_wake_trigger text,
    ADD COLUMN IF NOT EXISTS pending_wake_at timestamptz,
    ADD COLUMN IF NOT EXISTS last_attempt_trigger text,
    ADD COLUMN IF NOT EXISTS last_attempt_at timestamptz;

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
    UPDATE release_event_routing_handler_retry_selection_items i
    SET followup_due_at=wake_at,pending_wake_trigger='slot_release',pending_wake_at=wake_at
    FROM waiting w WHERE i.selection_id=w.selection_id AND i.position=w.position;

    IF FOUND THEN
        PERFORM pg_notify('release_event_routing_handler_retry_ready', '');
    ELSIF EXISTS (
        SELECT 1
        FROM release_event_routing_handler_retry_selection_items i
        JOIN event_delivery_slots source ON source.invocation_id=i.invocation_id
        WHERE i.state IN ('pending','waiting') AND i.followup_due_at<=wake_at
            AND source.account_id=OLD.account_id
    ) THEN
        -- A due follow-up may hold its row lock while recording a capacity wait.
        -- Append a wakeup without waiting on that transaction.
        WITH expired AS (
            SELECT id FROM release_event_routing_handler_retry_consumer_wakes
            WHERE expires_at<=wake_at
            ORDER BY expires_at,id
            LIMIT 1 FOR UPDATE SKIP LOCKED
        )
        DELETE FROM release_event_routing_handler_retry_consumer_wakes w
        USING expired e WHERE w.id=e.id;

        INSERT INTO release_event_routing_handler_retry_consumer_wakes
            (account_id,app_id,subscription_id,release_xid,released_at,expires_at)
        VALUES (OLD.account_id,OLD.app_id,OLD.subscription_id,pg_current_xact_id(),wake_at,wake_at+interval '1 minute');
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
    ELSIF EXISTS (
        SELECT 1
        FROM release_event_routing_handler_retry_selection_items i
        JOIN event_delivery_slots source ON source.invocation_id=i.invocation_id
        WHERE i.state IN ('pending','waiting') AND i.followup_due_at<=wake_at
            AND source.account_id=OLD.account_id
    ) THEN
        -- A due follow-up may hold its row lock while recording a capacity wait.
        -- Append a wakeup without waiting on that transaction.
        WITH expired AS (
            SELECT id FROM release_event_routing_handler_retry_consumer_wakes
            WHERE expires_at<=wake_at
            ORDER BY expires_at,id
            LIMIT 1 FOR UPDATE SKIP LOCKED
        )
        DELETE FROM release_event_routing_handler_retry_consumer_wakes w
        USING expired e WHERE w.id=e.id;

        INSERT INTO release_event_routing_handler_retry_consumer_wakes
            (account_id,app_id,subscription_id,release_xid,released_at,expires_at)
        VALUES (OLD.account_id,OLD.app_id,OLD.subscription_id,pg_current_xact_id(),wake_at,wake_at+interval '1 minute');
        PERFORM pg_notify('release_event_routing_handler_retry_ready', '');
    END IF;
    RETURN NULL;
END;
$$;

ALTER TABLE release_event_routing_handler_retry_selection_items
    DROP COLUMN pending_wake_trigger,
    DROP COLUMN pending_wake_at,
    DROP COLUMN last_attempt_trigger,
    DROP COLUMN last_attempt_at;

-- +goose StatementEnd
