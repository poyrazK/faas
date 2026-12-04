-- name: InsertReleaseEventRoutingHandlerRetrySelection :one
INSERT INTO release_event_routing_handler_retry_selections
    (id,batch_id,account_id,actor_account_id,idempotency_key,selection_sha256,confirmed_access,parent_selection_id,target_window_id)
SELECT sqlc.arg(id)::uuid,b.id,sqlc.arg(account_id)::uuid,sqlc.arg(actor_account_id)::uuid,
       sqlc.arg(idempotency_key)::uuid,sqlc.arg(selection_sha256)::text,sqlc.arg(confirmed_access)::jsonb,
       sqlc.narg(parent_selection_id)::uuid,sqlc.narg(target_window_id)::uuid
FROM release_event_routing_retry_batches b
WHERE b.id=sqlc.arg(batch_id)::uuid AND b.incident_id=sqlc.arg(incident_id)::uuid
ON CONFLICT (batch_id,actor_account_id,idempotency_key) DO NOTHING
RETURNING id;

-- name: FindReleaseEventRoutingHandlerRetrySelection :one
SELECT id,selection_sha256 FROM release_event_routing_handler_retry_selections
WHERE batch_id=$1 AND account_id=$2 AND actor_account_id=$3 AND idempotency_key=$4;

-- name: InsertReleaseEventRoutingHandlerRetrySelectionItems :exec
INSERT INTO release_event_routing_handler_retry_selection_items
    (selection_id,position,accepted_at,routing_generation,invocation_id,invocation_created_at,replay_generation,next_attempt_at,followup_due_at,protected_outbox_id)
SELECT sqlc.arg(selection_id)::uuid,position,accepted_at,routing_generation,invocation_id,invocation_created_at,replay_generation,
       CASE WHEN sqlc.arg(followup)::boolean THEN 'infinity'::timestamptz ELSE clock_timestamp() END,
       CASE WHEN sqlc.arg(followup)::boolean THEN clock_timestamp() END,
       protected_outbox_id
FROM jsonb_to_recordset(sqlc.arg(items)::jsonb) AS input(
    position integer,accepted_at timestamptz,routing_generation bigint,invocation_id uuid,invocation_created_at timestamptz,replay_generation bigint,
    protected_outbox_id bigint);

-- name: ReadReleaseEventRoutingHandlerRetrySelections :many
WITH selection AS (
    SELECT s.id,s.batch_id,s.account_id,s.created_at,s.cancelled_at,s.cancelled_by_account_id,s.parent_selection_id,s.target_deployment_id,s.receipt_protection_until
    FROM release_event_routing_handler_retry_selections s
    JOIN release_event_routing_retry_batches b ON b.id=s.batch_id
    WHERE b.incident_id=sqlc.arg(incident_id)::uuid
        AND (sqlc.narg(batch_id)::uuid IS NULL OR b.id=sqlc.narg(batch_id)::uuid)
        AND s.account_id=sqlc.arg(account_id)::uuid
        AND (sqlc.narg(selection_id)::uuid IS NULL OR s.id=sqlc.narg(selection_id)::uuid)
        AND (sqlc.narg(after_id)::uuid IS NULL OR (s.created_at,s.id)<(
            SELECT c.created_at,c.id FROM release_event_routing_handler_retry_selections c
            WHERE c.id=sqlc.narg(after_id)::uuid AND c.account_id=sqlc.arg(account_id)::uuid))
    ORDER BY s.created_at DESC,s.id DESC LIMIT sqlc.arg(page_limit)::integer
)
SELECT selection.id,selection.batch_id,selection.created_at,selection.cancelled_at,selection.cancelled_by_account_id,
       selection.parent_selection_id,selection.target_deployment_id,selection.receipt_protection_until,
       i.position,i.state,i.reason,i.replay_invocation_id,i.cancelled_by_operator,i.accepted_at,i.routing_generation,
       i.wait_reason,i.next_attempt_at,i.followup_due_at,i.capacity_wait_started_at,
       i.last_attempt_at,coalesce(i.last_attempt_trigger,'')::text AS last_attempt_trigger,
       CASE WHEN i.capacity_wait_account_id IS NULL THEN ''
            WHEN i.capacity_wait_subscription_id IS NOT NULL THEN 'consumer'
            WHEN i.capacity_wait_app_id IS NOT NULL THEN 'app'
            ELSE 'account' END::text AS capacity_wait_scope,
       CASE WHEN i.state IN ('pending','waiting') AND selection.receipt_protection_until IS NOT NULL THEN
           EXISTS (SELECT 1 FROM event_fanout_outbox o WHERE o.id=i.protected_outbox_id
               AND o.account_id=selection.account_id AND o.created_at=i.accepted_at)
       ELSE false END AS protected_receipt_retained,
       coalesce(f.invocation_created_at,h.invocation_created_at)::timestamptz AS replay_created_at,
       coalesce(f.replay_generation,h.replay_generation,0)::bigint AS linked_replay_generation,
       coalesce(f.terminal_state,h.terminal_state,'')::text AS terminal_state,
       coalesce(f.terminal_attempts,h.terminal_attempts,0)::integer AS terminal_attempts,
       coalesce(f.completed_at,h.completed_at)::timestamptz AS completed_at,
       coalesce(f.recorded_at,h.recorded_at)::timestamptz AS recorded_at,coalesce(inv.state,'')::text AS invocation_state,
       coalesce(inv.outcome,'')::text AS invocation_outcome,coalesce(inv.attempts,0)::integer AS invocation_attempts,
       inv.completed_at AS invocation_completed_at
FROM selection JOIN release_event_routing_handler_retry_selection_items i ON i.selection_id=selection.id
LEFT JOIN release_event_routing_retry_batch_handler_replays h ON h.batch_id=selection.batch_id AND h.position=i.position
    AND h.invocation_id=i.replay_invocation_id AND selection.parent_selection_id IS NULL
LEFT JOIN release_event_routing_handler_followup_replays f ON f.selection_id=selection.id AND f.position=i.position
    AND f.invocation_id=i.replay_invocation_id
LEFT JOIN invocations inv ON inv.id=i.replay_invocation_id AND inv.created_at=coalesce(f.invocation_created_at,h.invocation_created_at)
    AND inv.replay_generation=coalesce(f.replay_generation,h.replay_generation)
    AND coalesce(f.terminal_state,h.terminal_state) IS NULL
WHERE (sqlc.narg(item_position)::integer IS NULL OR i.position=sqlc.narg(item_position)::integer)
ORDER BY selection.created_at DESC,selection.id DESC,i.position;

-- name: CheckReleaseEventRoutingHandlerRetryHistory :one
SELECT (sqlc.narg(batch_id)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM release_event_routing_retry_batches
    WHERE id=sqlc.narg(batch_id)::uuid AND incident_id=sqlc.arg(incident_id)::uuid
)) AS batch_found,
(sqlc.narg(after_id)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM release_event_routing_handler_retry_selections s
    JOIN release_event_routing_retry_batches b ON b.id=s.batch_id
    WHERE s.id=sqlc.narg(after_id)::uuid AND s.account_id=sqlc.arg(account_id)::uuid
        AND b.incident_id=sqlc.arg(incident_id)::uuid
        AND (sqlc.narg(batch_id)::uuid IS NULL OR b.id=sqlc.narg(batch_id)::uuid)
)) AS cursor_found;

-- name: LockReleaseEventRoutingHandlerRetrySelectionForCancellation :one
SELECT s.id FROM release_event_routing_handler_retry_selections s
JOIN release_event_routing_retry_batches b ON b.id=s.batch_id
WHERE s.id=sqlc.arg(selection_id)::uuid AND b.id=sqlc.arg(batch_id)::uuid
    AND b.incident_id=sqlc.arg(incident_id)::uuid AND s.account_id=sqlc.arg(account_id)::uuid
FOR UPDATE OF s;

-- name: CancelRemainingReleaseEventRoutingHandlerRetrySelectionItems :execrows
UPDATE release_event_routing_handler_retry_selection_items
SET state='skipped',reason='',wait_reason='',cancelled_by_operator=true,
    capacity_wait_account_id=NULL,capacity_wait_app_id=NULL,capacity_wait_subscription_id=NULL,capacity_wait_started_at=NULL,
    capacity_wait_snapshot=NULL,pending_wake_trigger=NULL,pending_wake_at=NULL,pending_wake_recorded_at=NULL
WHERE selection_id=$1 AND state IN ('pending','waiting');

-- name: RecordReleaseEventRoutingHandlerRetrySelectionCancellation :exec
UPDATE release_event_routing_handler_retry_selections
SET cancelled_at=clock_timestamp(),cancelled_by_account_id=sqlc.arg(actor_account_id)::uuid
WHERE id=sqlc.arg(selection_id)::uuid;

-- Claims with a transaction advisory lock and no row lock, like
-- NextReleaseEventRoutingDeferredRetry: the worker locks the grant, then the
-- item (LockReleaseEventRoutingHandlerRetrySelectionItem), as cancellation does.
-- name: ClaimReleaseEventRoutingHandlerRetrySelectionItem :one
WITH due AS MATERIALIZED (
    SELECT i.selection_id,i.position,
           ('gregale.routing-retry.handler.'||i.selection_id::text||'.'||i.position::text)::text AS claim_key
    FROM release_event_routing_handler_retry_selection_items i
    WHERE i.state IN ('pending','waiting') AND (i.next_attempt_at<=sqlc.arg(now_at)::timestamptz
        OR i.followup_due_at<=sqlc.arg(now_at)::timestamptz)
        AND NOT ('gregale.routing-retry.handler.'||i.selection_id::text||'.'||i.position::text)=ANY(coalesce(sqlc.arg(skip_keys)::text[],'{}'::text[]))
    ORDER BY coalesce(
        coalesce(i.pending_wake_at=i.followup_due_at AND i.pending_wake_trigger IS NOT NULL,false)
            <> sqlc.narg(event_wake_first)::boolean,false),
        coalesce(i.followup_due_at,i.next_attempt_at),i.selection_id,i.position
    LIMIT sqlc.arg(claim_window)::int
), picked AS MATERIALIZED (
    SELECT due.selection_id,due.position,due.claim_key FROM due
    WHERE pg_try_advisory_xact_lock(hashtextextended(due.claim_key,0))
    LIMIT 1
), claimed AS (
    SELECT i.selection_id,i.position,i.accepted_at,i.routing_generation,i.invocation_id,i.invocation_created_at,i.replay_generation,
           s.batch_id,s.account_id,s.confirmed_access,s.parent_selection_id,s.target_window_id,s.target_deployment_id,b.incident_id,w.app_id,w.deployment_id,
           pg_current_snapshot()::text AS claim_snapshot,clock_timestamp()::timestamptz AS attempt_at,p.claim_key
    FROM picked p
    JOIN release_event_routing_handler_retry_selection_items i ON i.selection_id=p.selection_id AND i.position=p.position
    JOIN release_event_routing_handler_retry_selections s ON s.id=i.selection_id
    JOIN release_event_routing_retry_batches b ON b.id=s.batch_id
    JOIN release_event_routing_incidents incident ON incident.id=b.incident_id
    JOIN release_event_windows w ON w.id=incident.window_id
)
SELECT c.* FROM claimed c;

-- Locks a claimed item and reads, under that lock, what wakes write after the
-- claim: the trigger of this attempt and whether it rechecks capacity.
-- name: LockReleaseEventRoutingHandlerRetrySelectionItem :one
WITH locked AS (
    SELECT i.selection_id,i.position,i.failed_attempts,i.contended_attempts,
           coalesce(CASE WHEN i.pending_wake_at=i.followup_due_at THEN i.pending_wake_trigger END,'scheduled_check')::text AS attempt_trigger,
           (i.state='waiting' AND i.wait_reason='delivery_capacity')::boolean AS capacity_recheck,
           CASE WHEN i.pending_wake_at=i.followup_due_at THEN coalesce(i.pending_wake_recorded_at,i.pending_wake_at)
                END::timestamptz AS wake_recorded_at
    FROM release_event_routing_handler_retry_selection_items i
    WHERE i.selection_id=sqlc.arg(selection_id)::uuid AND i.position=sqlc.arg(position)::integer
        AND i.state IN ('pending','waiting') AND (i.next_attempt_at<=sqlc.arg(now_at)::timestamptz OR i.followup_due_at<=sqlc.arg(now_at)::timestamptz)
    FOR UPDATE
)
SELECT l.failed_attempts,l.contended_attempts,l.attempt_trigger,l.capacity_recheck,l.wake_recorded_at,
    CASE WHEN l.capacity_recheck AND l.attempt_trigger='scheduled_check' THEN EXISTS (
        SELECT 1 FROM release_event_routing_handler_retry_slot_release_wait_matches m
        WHERE m.selection_id=l.selection_id AND m.position=l.position
    ) ELSE false END::boolean AS pending_slot_release
FROM locked l;

-- name: ReadReleaseEventRoutingHandlerRetryWakeHealth :one
-- A wake is ready once its follow-up is due (pending_wake_at, the index
-- range). Its age runs from when it was recorded: a postponed attempt moves
-- pending_wake_at with the follow-up but keeps pending_wake_recorded_at, and is
-- not ready again until the postponed follow-up is due.
SELECT count(*)::bigint AS ready_wakes,
    coalesce(extract(epoch FROM statement_timestamp()-min(coalesce(pending_wake_recorded_at,pending_wake_at))),0)::double precision AS oldest_ready_wake_seconds
FROM release_event_routing_handler_retry_selection_items
WHERE state='waiting' AND wait_reason='delivery_capacity'
    AND pending_wake_trigger IN ('slot_release','consumer_limit_increase','account_plan_upgrade')
    AND pending_wake_at=followup_due_at AND pending_wake_at<=statement_timestamp();

-- name: ReadReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth :one
SELECT count(*)::bigint AS wakes_awaiting_reconciliation,
    coalesce(extract(epoch FROM statement_timestamp()-min(w.released_at)),0)::double precision AS oldest_wake_seconds
FROM release_event_routing_handler_retry_consumer_wakes w
JOIN LATERAL (
    SELECT 1 FROM release_event_routing_handler_retry_slot_release_matches m WHERE m.wake_id=w.id LIMIT 1
) eligible ON true
WHERE w.expires_at>statement_timestamp();

-- name: ReconcileReleaseEventRoutingHandlerRetryCapacityWake :one
WITH waiting AS (
    SELECT m.wake_id AS id,m.selection_id,m.position,m.released_at
    FROM release_event_routing_handler_retry_slot_release_matches m
    JOIN release_event_routing_handler_retry_consumer_wakes scope ON scope.id=m.wake_id
    -- Start by age, then scan the account keys after the last committed wake and wrap.
    ORDER BY scope.account_id<=sqlc.narg(after_account)::uuid NULLS FIRST,
        CASE WHEN sqlc.narg(after_account)::uuid IS NOT NULL THEN scope.account_id END,
        m.capacity_wait_started_at,m.selection_id,m.position,m.released_at,m.wake_id
    LIMIT 1 FOR UPDATE OF m SKIP LOCKED
), advanced AS (
    UPDATE release_event_routing_handler_retry_selection_items i
    SET followup_due_at=statement_timestamp(),pending_wake_at=statement_timestamp(),pending_wake_trigger='slot_release',
        pending_wake_recorded_at=w.released_at
    FROM waiting w WHERE i.selection_id=w.selection_id AND i.position=w.position
    RETURNING w.id
), consumed AS (
    DELETE FROM release_event_routing_handler_retry_consumer_wakes w
    USING advanced a WHERE w.id=a.id
    RETURNING w.account_id
), expired AS (
    SELECT id FROM release_event_routing_handler_retry_consumer_wakes
    WHERE expires_at<=statement_timestamp()
    ORDER BY expires_at,id
    LIMIT 100 FOR UPDATE SKIP LOCKED
), pruned AS (
    DELETE FROM release_event_routing_handler_retry_consumer_wakes w
    USING expired e WHERE w.id=e.id
    RETURNING w.id
)
SELECT (EXISTS (SELECT 1 FROM consumed) OR EXISTS (SELECT 1 FROM pruned))::boolean AS worked,
    (SELECT account_id FROM consumed)::uuid AS reconciled_account_id;

-- name: ReadReleaseEventRoutingHandlerRetryConsumerIncreaseWakeHealth :one
SELECT count(*)::bigint AS wakes_awaiting_reconciliation,
    coalesce(extract(epoch FROM statement_timestamp()-min(w.increased_at)),0)::double precision AS oldest_wake_seconds
FROM release_event_routing_handler_retry_consumer_increase_wakes w
JOIN LATERAL (
    SELECT 1 FROM release_event_routing_handler_retry_consumer_increase_matches m WHERE m.wake_id=w.id LIMIT 1
) eligible ON true
WHERE w.expires_at>statement_timestamp();

-- name: ReconcileReleaseEventRoutingHandlerRetryConsumerIncreaseWake :one
WITH waiting AS (
    SELECT m.wake_id AS id,m.selection_id,m.position,m.increased_at
    FROM release_event_routing_handler_retry_consumer_increase_matches m
    ORDER BY m.capacity_wait_started_at,m.selection_id,m.position,m.increased_at,m.wake_id
    LIMIT 1 FOR UPDATE OF m SKIP LOCKED
), advanced AS (
    UPDATE release_event_routing_handler_retry_selection_items i
    SET followup_due_at=statement_timestamp(),pending_wake_at=statement_timestamp(),pending_wake_trigger='consumer_limit_increase',
        pending_wake_recorded_at=w.increased_at
    FROM waiting w WHERE i.selection_id=w.selection_id AND i.position=w.position
    RETURNING w.id
), consumed AS (
    DELETE FROM release_event_routing_handler_retry_consumer_increase_wakes w
    USING advanced a WHERE w.id=a.id
    RETURNING w.id
), expired AS (
    SELECT id FROM release_event_routing_handler_retry_consumer_increase_wakes
    WHERE expires_at<=statement_timestamp()
    ORDER BY expires_at,id
    LIMIT 100 FOR UPDATE SKIP LOCKED
), pruned AS (
    DELETE FROM release_event_routing_handler_retry_consumer_increase_wakes w
    USING expired e WHERE w.id=e.id
    RETURNING w.id
)
SELECT (EXISTS (SELECT 1 FROM consumed) OR EXISTS (SELECT 1 FROM pruned))::boolean AS worked;

-- name: WakeReleaseEventRoutingHandlerRetryConsumerWaits :exec
WITH waiting AS (
    SELECT i.selection_id,i.position
    FROM release_event_routing_handler_retry_selection_items i
    WHERE i.state='waiting' AND i.wait_reason='delivery_capacity' AND i.capacity_wait_started_at IS NOT NULL
        AND i.capacity_wait_account_id=sqlc.arg(account_id)::uuid AND i.capacity_wait_app_id=sqlc.arg(app_id)::uuid
        AND i.capacity_wait_subscription_id=sqlc.arg(subscription_id)::text AND i.followup_due_at>statement_timestamp()
    ORDER BY i.capacity_wait_started_at,i.selection_id,i.position
    LIMIT sqlc.arg(slot_count)::integer FOR UPDATE OF i SKIP LOCKED
), advanced AS (
    UPDATE release_event_routing_handler_retry_selection_items i
    SET followup_due_at=statement_timestamp(),pending_wake_at=statement_timestamp(),pending_wake_trigger='consumer_limit_increase',
        pending_wake_recorded_at=NULL
    FROM waiting w WHERE i.selection_id=w.selection_id AND i.position=w.position
    RETURNING i.selection_id
), in_flight AS (
    -- Save only the unused slots that could wake follow-ups already due to run.
    SELECT 1
    FROM release_event_routing_handler_retry_selection_items i
    JOIN event_delivery_slots source ON source.invocation_id=i.invocation_id
    WHERE i.state IN ('pending','waiting') AND i.followup_due_at<=statement_timestamp()
        AND source.account_id=sqlc.arg(account_id)::uuid AND source.app_id=sqlc.arg(app_id)::uuid
        AND source.subscription_id=sqlc.arg(subscription_id)::text
    LIMIT (SELECT sqlc.arg(slot_count)::integer-count(*) FROM advanced)
), saved AS (
    INSERT INTO release_event_routing_handler_retry_consumer_increase_wakes
        (account_id,app_id,subscription_id,increase_xid,increased_at,expires_at)
    SELECT sqlc.arg(account_id)::uuid,sqlc.arg(app_id)::uuid,sqlc.arg(subscription_id)::text,
        pg_current_xact_id(),statement_timestamp(),statement_timestamp()+interval '1 minute'
    FROM in_flight
    RETURNING id
)
SELECT pg_notify(sqlc.arg(channel)::text, '') WHERE EXISTS (SELECT 1 FROM advanced) OR EXISTS (SELECT 1 FROM saved);

-- name: ClearReleaseEventRoutingHandlerRetryPlanWake :exec
DELETE FROM release_event_routing_handler_retry_plan_wakes WHERE account_id=$1;

-- name: WakeReleaseEventRoutingHandlerRetryPlanWaits :exec
WITH live_by_consumer AS MATERIALIZED (
    SELECT app_id,subscription_id,count(*) AS slots
    FROM event_delivery_slots
    WHERE account_id=sqlc.arg(account_id)::uuid AND live
    GROUP BY app_id,subscription_id
), live_by_app AS (
    SELECT app_id,sum(slots)::bigint AS slots FROM live_by_consumer GROUP BY app_id
), account_room AS (
    SELECT sqlc.arg(account_limit)::integer-coalesce(sum(slots)::bigint,0) AS room,
        sqlc.arg(previous_account_limit)::integer-coalesce(sum(slots)::bigint,0) AS previous_room
    FROM live_by_app
), measured_waits AS (
    SELECT i.selection_id,i.position,i.invocation_id,i.capacity_wait_started_at,
        i.capacity_wait_app_id,i.capacity_wait_subscription_id,source.app_id,source.subscription_id,
        i.followup_due_at<=statement_timestamp() AS in_flight,
        least(sqlc.arg(consumer_limit)::integer,
            coalesce(nullif(control.max_pending_deliveries,0),sqlc.arg(consumer_limit)::integer))-coalesce(consumer_load.slots,0) AS consumer_room,
        least(sqlc.arg(previous_consumer_limit)::integer,
            coalesce(nullif(control.max_pending_deliveries,0),sqlc.arg(previous_consumer_limit)::integer))-coalesce(consumer_load.slots,0) AS previous_consumer_room,
        sqlc.arg(app_limit)::integer-coalesce(app_load.slots,0) AS app_room,
        sqlc.arg(previous_app_limit)::integer-coalesce(app_load.slots,0) AS previous_app_room
    FROM release_event_routing_handler_retry_selection_items i
    JOIN event_delivery_slots source ON source.invocation_id=i.invocation_id
    LEFT JOIN live_by_consumer consumer_load ON consumer_load.app_id=source.app_id AND consumer_load.subscription_id=source.subscription_id
    LEFT JOIN live_by_app app_load ON app_load.app_id=source.app_id
    LEFT JOIN event_subscription_delivery_controls control ON control.account_id=source.account_id AND control.app_id=source.app_id
        AND control.subscription_id::text=source.subscription_id
    WHERE source.account_id=sqlc.arg(account_id)::uuid AND i.state IN ('pending','waiting')
        AND (i.followup_due_at<=statement_timestamp() OR (
            i.followup_due_at>statement_timestamp() AND i.state='waiting' AND i.wait_reason='delivery_capacity'
            AND i.capacity_wait_started_at IS NOT NULL AND i.capacity_wait_account_id=source.account_id
            AND (i.capacity_wait_app_id IS NULL OR i.capacity_wait_app_id=source.app_id)
            AND (i.capacity_wait_subscription_id IS NULL OR i.capacity_wait_subscription_id=source.subscription_id)
        ))
), eligible_waits AS MATERIALIZED (
    SELECT w.* FROM measured_waits w CROSS JOIN account_room a
    WHERE least(w.consumer_room,w.app_room,a.room)>
        greatest(0,least(w.previous_consumer_room,w.previous_app_room,a.previous_room))
), consumer_waits AS (
    SELECT w.*,row_number() OVER (PARTITION BY w.app_id,w.subscription_id
        ORDER BY w.capacity_wait_started_at,w.selection_id,w.position) AS consumer_order
    FROM eligible_waits w WHERE NOT w.in_flight
), app_waits AS (
    SELECT c.*,row_number() OVER (PARTITION BY c.app_id ORDER BY c.capacity_wait_started_at,c.selection_id,c.position) AS app_order
    FROM consumer_waits c WHERE c.consumer_order<=c.consumer_room
), waiting AS (
    SELECT i.selection_id,i.position,w.app_id,w.subscription_id FROM app_waits w
    JOIN release_event_routing_handler_retry_selection_items i USING (selection_id,position)
    WHERE w.app_order<=w.app_room AND i.invocation_id=w.invocation_id
        AND i.state='waiting' AND i.wait_reason='delivery_capacity' AND i.capacity_wait_started_at=w.capacity_wait_started_at
        AND i.capacity_wait_account_id=sqlc.arg(account_id)::uuid AND i.followup_due_at>clock_timestamp()
        AND i.capacity_wait_app_id IS NOT DISTINCT FROM w.capacity_wait_app_id
        AND i.capacity_wait_subscription_id IS NOT DISTINCT FROM w.capacity_wait_subscription_id
    ORDER BY w.capacity_wait_started_at,i.selection_id,i.position
    LIMIT (SELECT greatest(0,room)-greatest(0,previous_room) FROM account_room) FOR UPDATE OF i SKIP LOCKED
), advanced AS (
    UPDATE release_event_routing_handler_retry_selection_items i
    SET followup_due_at=statement_timestamp(),pending_wake_at=statement_timestamp(),pending_wake_trigger='account_plan_upgrade',
        pending_wake_recorded_at=NULL
    FROM waiting w WHERE i.selection_id=w.selection_id AND i.position=w.position
    RETURNING w.app_id,w.subscription_id
), remaining_by_consumer AS (
    -- Carry forward only capacity that could help an in-flight follow-up.
    -- Immediate wakeups already used room at all three levels.
    SELECT w.app_id,w.subscription_id,
        max(w.consumer_room)-(SELECT count(*) FROM advanced a WHERE a.app_id=w.app_id AND a.subscription_id=w.subscription_id) AS consumer_slots,
        max(w.app_room)-(SELECT count(*) FROM advanced a WHERE a.app_id=w.app_id) AS app_slots
    FROM eligible_waits w
    WHERE w.in_flight
    GROUP BY w.app_id,w.subscription_id
), remaining_by_app AS (
    SELECT app_id,max(app_slots) AS app_slots,jsonb_object_agg(subscription_id,consumer_slots) AS consumer_slots
    FROM remaining_by_consumer
    WHERE consumer_slots>0 AND app_slots>0
    GROUP BY app_id
), remaining AS (
    SELECT greatest(0,a.room)-greatest(0,a.previous_room)-(SELECT count(*) FROM advanced) AS account_slots,
        (SELECT jsonb_object_agg(app_id,app_slots) FROM remaining_by_app) AS app_slots,
        (SELECT jsonb_object_agg(app_id,consumer_slots) FROM remaining_by_app) AS consumer_slots
    FROM account_room a
), saved AS (
    INSERT INTO release_event_routing_handler_retry_plan_wakes
        (account_id,plan,upgrade_xid,upgraded_at,expires_at,account_limit,app_limit,consumer_limit,account_slots,app_slots,consumer_slots)
    SELECT sqlc.arg(account_id)::uuid,sqlc.arg(plan)::text,pg_current_xact_id(),statement_timestamp(),
        statement_timestamp()+interval '1 minute',sqlc.arg(account_limit)::integer,sqlc.arg(app_limit)::integer,
        sqlc.arg(consumer_limit)::integer,r.account_slots,r.app_slots,r.consumer_slots
    FROM remaining r WHERE r.account_slots>0 AND r.app_slots IS NOT NULL
    RETURNING account_id
)
SELECT pg_notify(sqlc.arg(channel)::text, '') WHERE EXISTS (SELECT 1 FROM advanced) OR EXISTS (SELECT 1 FROM saved);

-- name: ReadReleaseEventRoutingHandlerRetryPlanWakeHealth :one
SELECT count(*)::bigint AS wakes_awaiting_reconciliation,
    coalesce(extract(epoch FROM statement_timestamp()-min(eligible.upgraded_at)),0)::double precision AS oldest_wake_seconds
FROM (
    SELECT DISTINCT account_id,upgraded_at FROM release_event_routing_handler_retry_plan_wake_matches
) eligible;

-- name: ReconcileReleaseEventRoutingHandlerRetryPlanWake :one
WITH waiting AS (
    SELECT m.account_id,m.selection_id,m.position,m.invocation_id,m.upgraded_at
    FROM release_event_routing_handler_retry_plan_wake_matches m
    ORDER BY m.capacity_wait_started_at,m.selection_id,m.position,m.upgraded_at
    LIMIT 1 FOR UPDATE OF m SKIP LOCKED
), advanced AS (
    UPDATE release_event_routing_handler_retry_selection_items i
    SET followup_due_at=statement_timestamp(),pending_wake_at=statement_timestamp(),pending_wake_trigger='account_plan_upgrade',
        pending_wake_recorded_at=w.upgraded_at
    FROM waiting w JOIN event_delivery_slots source ON source.invocation_id=w.invocation_id AND source.account_id=w.account_id
    WHERE i.selection_id=w.selection_id AND i.position=w.position
    RETURNING w.account_id,source.app_id,source.subscription_id
), debited AS (
    UPDATE release_event_routing_handler_retry_plan_wakes w SET account_slots=w.account_slots-1,
        app_slots=jsonb_set(w.app_slots,ARRAY[a.app_id::text],to_jsonb((w.app_slots->>a.app_id::text)::bigint-1),false),
        consumer_slots=jsonb_set(w.consumer_slots,ARRAY[a.app_id::text,a.subscription_id],
            to_jsonb((w.consumer_slots->a.app_id::text->>a.subscription_id)::bigint-1),false)
    FROM advanced a WHERE w.account_id=a.account_id
    RETURNING w.account_id
), expired AS (
    SELECT account_id FROM release_event_routing_handler_retry_plan_wakes
    WHERE expires_at<=statement_timestamp()
    ORDER BY expires_at,account_id
    LIMIT 100 FOR UPDATE SKIP LOCKED
), pruned AS (
    DELETE FROM release_event_routing_handler_retry_plan_wakes w
    USING expired e WHERE w.account_id=e.account_id
    RETURNING w.account_id
)
SELECT (EXISTS (SELECT 1 FROM debited) OR EXISTS (SELECT 1 FROM pruned))::boolean AS worked;

-- name: FinishReleaseEventRoutingHandlerRetrySelectionItem :exec
WITH capacity_slot AS (
    SELECT slot.account_id,slot.app_id,slot.subscription_id
    FROM (SELECT sqlc.narg(capacity_wait_source_id)::uuid AS invocation_id) source
    LEFT JOIN event_delivery_slots slot USING (invocation_id)
), saved AS (
    UPDATE release_event_routing_handler_retry_selection_items i
    SET state=sqlc.arg(state)::text,replay_invocation_id=sqlc.narg(replay_invocation_id)::uuid,
        reason=CASE WHEN sqlc.arg(state)::text='skipped' THEN sqlc.arg(reason)::text ELSE '' END,
        wait_reason=CASE WHEN sqlc.arg(state)::text='waiting' THEN sqlc.arg(reason)::text ELSE '' END,
        next_attempt_at=CASE WHEN followup_due_at IS NULL THEN sqlc.arg(next_attempt_at)::timestamptz ELSE next_attempt_at END,
        followup_due_at=CASE WHEN followup_due_at IS NOT NULL THEN sqlc.arg(next_attempt_at)::timestamptz END,
        last_attempt_at=coalesce(sqlc.narg(last_attempt_at)::timestamptz,i.last_attempt_at),
        failed_attempts=sqlc.arg(failed_attempts)::integer,contended_attempts=sqlc.arg(contended_attempts)::integer,
        last_attempt_trigger=CASE WHEN sqlc.narg(last_attempt_at)::timestamptz IS NOT NULL
            THEN sqlc.arg(last_attempt_trigger)::text ELSE i.last_attempt_trigger END,
        pending_wake_trigger=NULL,pending_wake_at=NULL,pending_wake_recorded_at=NULL,
        capacity_wait_account_id=slot.account_id,
        capacity_wait_app_id=CASE WHEN sqlc.arg(capacity_wait_scope)::text IN ('consumer','app') THEN slot.app_id END,
        capacity_wait_subscription_id=CASE WHEN sqlc.arg(capacity_wait_scope)::text='consumer' THEN slot.subscription_id END,
        capacity_wait_started_at=CASE WHEN slot.account_id IS NOT NULL THEN coalesce(i.capacity_wait_started_at,clock_timestamp()) END,
        capacity_wait_snapshot=CASE WHEN slot.account_id IS NOT NULL AND sqlc.arg(capacity_wait_scope)::text IN ('consumer','app','account')
            THEN sqlc.arg(claim_snapshot)::text::pg_snapshot END
    FROM capacity_slot slot
    WHERE i.selection_id=sqlc.arg(selection_id)::uuid AND i.position=sqlc.arg(position)::integer
    RETURNING i.capacity_wait_snapshot
)
SELECT pg_notify(sqlc.arg(channel)::text, '') WHERE EXISTS (SELECT 1 FROM saved WHERE capacity_wait_snapshot IS NOT NULL);

-- Records an attempt that waited on a lock too long. The item keeps its state,
-- wait reason and capacity wait, so a capacity wait stays on the slot-release
-- wake path; only when it is next tried changes. A recorded event wake moves
-- with the follow-up, so the next attempt still runs as that wake (wake-first
-- order, trigger and wake-to-claim latency from the original wake time).
-- name: PostponeReleaseEventRoutingHandlerRetrySelectionItem :exec
UPDATE release_event_routing_handler_retry_selection_items
SET next_attempt_at=CASE WHEN followup_due_at IS NULL THEN sqlc.arg(next_attempt_at)::timestamptz ELSE next_attempt_at END,
    followup_due_at=CASE WHEN followup_due_at IS NOT NULL THEN sqlc.arg(next_attempt_at)::timestamptz END,
    failed_attempts=sqlc.arg(failed_attempts)::integer,contended_attempts=sqlc.arg(contended_attempts)::integer,
    last_attempt_at=sqlc.arg(last_attempt_at)::timestamptz,last_attempt_trigger=sqlc.arg(last_attempt_trigger)::text,
    pending_wake_trigger=CASE WHEN followup_due_at IS NOT NULL AND pending_wake_at=followup_due_at
        THEN pending_wake_trigger END,
    pending_wake_at=CASE WHEN followup_due_at IS NOT NULL AND pending_wake_at=followup_due_at
        THEN sqlc.arg(next_attempt_at)::timestamptz END,
    pending_wake_recorded_at=CASE WHEN followup_due_at IS NOT NULL AND pending_wake_at=followup_due_at
        THEN coalesce(pending_wake_recorded_at,pending_wake_at) END
WHERE selection_id=sqlc.arg(selection_id)::uuid AND position=sqlc.arg(position)::integer;

-- name: ScheduleReleaseEventRoutingHandlerRetrySelectionNotice :exec
INSERT INTO release_event_routing_handler_retry_selection_notices(selection_id,publisher_org_id,next_check_at,followup_due_at)
VALUES (sqlc.arg(selection_id)::uuid,sqlc.narg(publisher_org_id)::uuid,
        CASE WHEN sqlc.arg(followup)::boolean THEN 'infinity'::timestamptz ELSE clock_timestamp() END,
        CASE WHEN sqlc.arg(followup)::boolean THEN clock_timestamp() END);

-- name: ClaimReleaseEventRoutingHandlerRetrySelectionNotice :one
SELECT n.selection_id,n.publisher_org_id,s.batch_id,s.account_id,b.incident_id,w.app_id,w.deployment_id
FROM release_event_routing_handler_retry_selection_notices n
JOIN release_event_routing_handler_retry_selections s ON s.id=n.selection_id
JOIN release_event_routing_retry_batches b ON b.id=s.batch_id
JOIN release_event_routing_incidents incident ON incident.id=b.incident_id
JOIN release_event_windows w ON w.id=incident.window_id
WHERE n.processed_at IS NULL AND (n.next_check_at<=sqlc.arg(now_at)::timestamptz OR n.followup_due_at<=sqlc.arg(now_at)::timestamptz)
ORDER BY coalesce(n.followup_due_at,n.next_check_at),n.selection_id LIMIT 1 FOR UPDATE OF n SKIP LOCKED;

-- name: DeferReleaseEventRoutingHandlerRetrySelectionNotice :exec
UPDATE release_event_routing_handler_retry_selection_notices
SET next_check_at=CASE WHEN followup_due_at IS NULL THEN sqlc.arg(next_check_at)::timestamptz ELSE next_check_at END,
    followup_due_at=CASE WHEN followup_due_at IS NOT NULL THEN sqlc.arg(next_check_at)::timestamptz END
WHERE selection_id=sqlc.arg(selection_id)::uuid;

-- name: MarkReleaseEventRoutingHandlerRetrySelectionNoticeProcessed :exec
UPDATE release_event_routing_handler_retry_selection_notices SET processed_at=clock_timestamp() WHERE selection_id=$1;
