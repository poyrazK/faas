-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE VIEW release_event_routing_handler_retry_consumer_increase_matches AS
SELECT w.id AS wake_id,w.increased_at,i.selection_id,i.position,i.capacity_wait_started_at
FROM release_event_routing_handler_retry_consumer_increase_wakes w
JOIN release_event_routing_handler_retry_selection_items i ON i.capacity_wait_account_id=w.account_id
    AND i.capacity_wait_app_id=w.app_id AND i.capacity_wait_subscription_id=w.subscription_id
WHERE i.state='waiting' AND i.wait_reason='delivery_capacity' AND i.capacity_wait_started_at IS NOT NULL
    AND i.followup_due_at>statement_timestamp()
    AND NOT pg_visible_in_snapshot(w.increase_xid,i.capacity_wait_snapshot)
    AND w.expires_at>statement_timestamp();

-- The top-level FROM has only the wake and wait rows. Locking a match
-- therefore leaves the recorded delivery slot and capacity reads unlocked.
CREATE OR REPLACE VIEW release_event_routing_handler_retry_plan_wake_matches AS
WITH active AS MATERIALIZED (
    SELECT w.account_id FROM release_event_routing_handler_retry_plan_wakes w
    JOIN accounts a ON a.id=w.account_id AND a.plan=w.plan
    WHERE w.account_slots>0 AND w.expires_at>statement_timestamp()
), live_by_consumer AS MATERIALIZED (
    SELECT s.account_id,s.app_id,s.subscription_id,count(*) AS slots
    FROM event_delivery_slots s JOIN active a USING (account_id)
    WHERE s.live
    GROUP BY s.account_id,s.app_id,s.subscription_id
), live_by_app AS MATERIALIZED (
    SELECT account_id,app_id,sum(slots)::bigint AS slots FROM live_by_consumer GROUP BY account_id,app_id
), live_by_account AS (
    SELECT account_id,sum(slots)::bigint AS slots FROM live_by_app GROUP BY account_id
)
SELECT w.account_id,w.upgraded_at,i.selection_id,i.position,i.invocation_id,i.capacity_wait_started_at
FROM release_event_routing_handler_retry_plan_wakes w
JOIN release_event_routing_handler_retry_selection_items i ON i.capacity_wait_account_id=w.account_id
WHERE w.account_slots>0 AND w.expires_at>statement_timestamp()
    AND EXISTS (SELECT 1 FROM active a WHERE a.account_id=w.account_id)
    AND i.state='waiting' AND i.wait_reason='delivery_capacity' AND i.capacity_wait_started_at IS NOT NULL
    AND i.followup_due_at>statement_timestamp() AND NOT pg_visible_in_snapshot(w.upgrade_xid,i.capacity_wait_snapshot)
    AND EXISTS (
        SELECT 1 FROM event_delivery_slots source
        LEFT JOIN live_by_account account_load ON account_load.account_id=source.account_id
        LEFT JOIN live_by_app app_load ON app_load.account_id=source.account_id AND app_load.app_id=source.app_id
        LEFT JOIN live_by_consumer consumer_load ON consumer_load.account_id=source.account_id
            AND consumer_load.app_id=source.app_id AND consumer_load.subscription_id=source.subscription_id
        LEFT JOIN event_subscription_delivery_controls control ON control.account_id=source.account_id
            AND control.app_id=source.app_id AND control.subscription_id::text=source.subscription_id
        WHERE source.invocation_id=i.invocation_id AND source.account_id=w.account_id
            AND (i.capacity_wait_app_id IS NULL OR i.capacity_wait_app_id=source.app_id)
            AND (i.capacity_wait_subscription_id IS NULL OR i.capacity_wait_subscription_id=source.subscription_id)
            AND (w.app_slots->>source.app_id::text)::bigint>0
            AND (w.consumer_slots->source.app_id::text->>source.subscription_id)::bigint>0
            AND w.account_limit>coalesce(account_load.slots,0) AND w.app_limit>coalesce(app_load.slots,0)
            AND least(w.consumer_limit,coalesce(nullif(control.max_pending_deliveries,0),w.consumer_limit))>coalesce(consumer_load.slots,0)
    );

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP VIEW release_event_routing_handler_retry_plan_wake_matches;
DROP VIEW release_event_routing_handler_retry_consumer_increase_matches;
