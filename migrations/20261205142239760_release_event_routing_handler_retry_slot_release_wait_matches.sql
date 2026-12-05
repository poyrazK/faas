-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Scheduled claims and the reconciler share scope, snapshot and expiry checks.
CREATE OR REPLACE VIEW release_event_routing_handler_retry_slot_release_wait_matches AS
SELECT w.id AS wake_id,w.released_at,i.selection_id,i.position,i.capacity_wait_started_at,i.followup_due_at
FROM release_event_routing_handler_retry_consumer_wakes w
JOIN release_event_routing_handler_retry_selection_items i ON i.capacity_wait_account_id=w.account_id
    AND (i.capacity_wait_app_id IS NULL OR (
        i.capacity_wait_app_id=w.app_id
        AND (i.capacity_wait_subscription_id IS NULL OR i.capacity_wait_subscription_id=w.subscription_id)
    ))
WHERE i.state='waiting' AND i.wait_reason='delivery_capacity' AND i.capacity_wait_started_at IS NOT NULL
    -- Ignore releases the attempt could already see when it claimed the item.
    AND NOT pg_visible_in_snapshot(w.release_xid,i.capacity_wait_snapshot)
    AND w.expires_at>statement_timestamp();

-- Existing workers still reconcile only before the scheduled deadline.
CREATE OR REPLACE VIEW release_event_routing_handler_retry_slot_release_matches AS
SELECT wake_id,released_at,selection_id,position,capacity_wait_started_at
FROM release_event_routing_handler_retry_slot_release_wait_matches
WHERE followup_due_at>statement_timestamp();

-- +goose Down
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE VIEW release_event_routing_handler_retry_slot_release_matches AS
SELECT w.id AS wake_id,w.released_at,i.selection_id,i.position,i.capacity_wait_started_at
FROM release_event_routing_handler_retry_consumer_wakes w
JOIN release_event_routing_handler_retry_selection_items i ON i.capacity_wait_account_id=w.account_id
    AND (i.capacity_wait_app_id IS NULL OR (
        i.capacity_wait_app_id=w.app_id
        AND (i.capacity_wait_subscription_id IS NULL OR i.capacity_wait_subscription_id=w.subscription_id)
    ))
WHERE i.state='waiting' AND i.wait_reason='delivery_capacity' AND i.capacity_wait_started_at IS NOT NULL
    AND i.followup_due_at>statement_timestamp()
    AND NOT pg_visible_in_snapshot(w.release_xid,i.capacity_wait_snapshot)
    AND w.expires_at>statement_timestamp();

DROP VIEW release_event_routing_handler_retry_slot_release_wait_matches;
