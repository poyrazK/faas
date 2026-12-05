-- name: InsertReleaseEventRoutingRetryBatch :one
INSERT INTO release_event_routing_retry_batches(id,incident_id,actor_account_id,idempotency_key,selection_sha256,confirmed_access)
VALUES ($1,$2,$3,$4,$5,$6)
ON CONFLICT (incident_id,actor_account_id,idempotency_key) DO NOTHING
RETURNING id;

-- name: FindReleaseEventRoutingRetryBatchSubmission :one
SELECT id,selection_sha256 FROM release_event_routing_retry_batches
WHERE incident_id=$1 AND actor_account_id=$2 AND idempotency_key=$3;

-- name: ScheduleReleaseEventRoutingRetryBatchNotice :exec
INSERT INTO release_event_routing_retry_batch_notices(batch_id,account_id,publisher_org_id)
VALUES ($1,$2,$3);

-- name: ClaimReleaseEventRoutingRetryBatchNotice :one
SELECT n.batch_id,n.account_id,n.publisher_org_id,b.incident_id,w.deployment_id,w.app_id
FROM release_event_routing_retry_batch_notices n
JOIN release_event_routing_retry_batches b ON b.id=n.batch_id
JOIN release_event_routing_incidents incident ON incident.id=b.incident_id
JOIN release_event_windows w ON w.id=incident.window_id
WHERE n.processed_at IS NULL AND n.next_check_at<=sqlc.arg(now_at)::timestamptz
ORDER BY n.next_check_at,n.batch_id LIMIT 1 FOR UPDATE OF n SKIP LOCKED;

-- name: DeferReleaseEventRoutingRetryBatchNotice :exec
UPDATE release_event_routing_retry_batch_notices SET next_check_at=sqlc.arg(next_check_at)::timestamptz
WHERE batch_id=sqlc.arg(batch_id)::uuid;

-- name: MarkReleaseEventRoutingRetryBatchNoticeProcessed :exec
UPDATE release_event_routing_retry_batch_notices SET processed_at=clock_timestamp() WHERE batch_id=$1;

-- name: ClaimReleaseEventRoutingRetryHandlerNotice :one
SELECT n.batch_id,n.position,n.account_id,n.publisher_org_id,b.incident_id,w.deployment_id,w.app_id,
       d.job_id,d.outbox_id,d.accepted_at,d.routing_generation,
       d.invocation_id AS original_invocation_id,d.terminal_state AS original_state,
       d.terminal_attempts AS original_attempts,d.completed_at AS original_completed_at,d.recorded_at AS original_recorded_at,
       h.invocation_id AS replay_invocation_id,h.terminal_state AS replay_state,
       h.terminal_attempts AS replay_attempts,h.completed_at AS replay_completed_at,h.recorded_at AS replay_recorded_at
FROM release_event_routing_retry_handler_notices n
JOIN release_event_routing_retry_batches b ON b.id=n.batch_id
JOIN release_event_routing_incidents i ON i.id=b.incident_id
JOIN release_event_windows w ON w.id=i.window_id
JOIN release_event_routing_retry_batch_deliveries d ON d.batch_id=n.batch_id AND d.position=n.position
JOIN release_event_routing_retry_batch_handler_replays h ON h.batch_id=n.batch_id AND h.position=n.position
WHERE n.processed_at IS NULL AND n.queued_at<=sqlc.arg(now_at)::timestamptz
ORDER BY n.queued_at,n.batch_id,n.position LIMIT 1 FOR UPDATE OF n SKIP LOCKED;

-- name: MarkReleaseEventRoutingRetryHandlerNoticeProcessed :exec
UPDATE release_event_routing_retry_handler_notices SET processed_at=clock_timestamp() WHERE batch_id=$1 AND position=$2;

-- name: InsertReleaseEventRoutingRetryBatchItems :exec
INSERT INTO release_event_routing_retry_batch_items
    (batch_id,position,job_id,outbox_id,generation,accepted_at,event_source,event_id,state,reason)
SELECT b.id,input.position,input.job_id,input.outbox_id,input.generation,input.accepted_at,i.event_source,i.event_id,
       CASE WHEN i.job_id IS NULL THEN 'stopped' ELSE 'pending' END,
       CASE WHEN i.job_id IS NULL THEN 'attempt_changed' ELSE '' END
FROM release_event_routing_retry_batches b
CROSS JOIN jsonb_to_recordset(sqlc.arg(selection)::jsonb) AS input(
    position integer,job_id uuid,outbox_id bigint,generation bigint,accepted_at timestamptz)
LEFT JOIN release_event_routing_recoveries r ON r.job_id=input.job_id AND r.incident_id=b.incident_id
LEFT JOIN event_replay_job_items i ON i.job_id=r.job_id AND i.outbox_id=input.outbox_id AND i.accepted_at=input.accepted_at
WHERE b.id=sqlc.arg(batch_id)::uuid;

-- name: ListReleaseEventRoutingRetryBatches :many
WITH page AS (
    SELECT b.id,b.created_at,b.cancelled_at,b.cancelled_by_account_id FROM release_event_routing_retry_batches b
    WHERE b.incident_id=sqlc.arg(incident_id)::uuid
        AND (sqlc.narg(after_id)::uuid IS NULL OR (b.created_at,b.id)<(
            SELECT c.created_at,c.id FROM release_event_routing_retry_batches c
            WHERE c.id=sqlc.narg(after_id)::uuid AND c.incident_id=b.incident_id))
    ORDER BY b.created_at DESC,b.id DESC LIMIT sqlc.arg(page_limit)::integer
)
SELECT page.id,page.created_at,page.cancelled_at,page.cancelled_by_account_id,count(*) AS item_count,
       count(*) FILTER (WHERE i.state='pending') AS pending_count,
       count(*) FILTER (WHERE i.state='waiting') AS waiting_count,
       count(*) FILTER (WHERE i.state='queued') AS queued_count,
       count(*) FILTER (WHERE i.state='stopped') AS stopped_count,
       count(*) FILTER (WHERE i.reason='cancelled_by_operator') AS cancelled_count
FROM page JOIN release_event_routing_retry_batch_items i ON i.batch_id=page.id
GROUP BY page.id,page.created_at,page.cancelled_at,page.cancelled_by_account_id
ORDER BY page.created_at DESC,page.id DESC;

-- name: ListReleaseEventRoutingRetryBatchItems :many
SELECT b.created_at,b.cancelled_at,b.cancelled_by_account_id,
       i.position,i.job_id,i.outbox_id,i.generation,i.accepted_at,i.event_source,i.event_id,i.state,i.reason,
       d.routing_generation,coalesce(d.routing_state,'')::text AS delivery_routing_state,
       coalesce(d.routing_reason,'')::text AS delivery_routing_reason,
       coalesce(r.state,'')::text AS live_routing_state,
       coalesce(d.terminal_state,'')::text AS terminal_state,coalesce(d.terminal_attempts,0)::integer AS terminal_attempts,
       d.completed_at,d.recorded_at,
       coalesce(inv.state,'')::text AS invocation_state,coalesce(inv.outcome,'')::text AS invocation_outcome,
       coalesce(inv.attempts,0)::integer AS invocation_attempts,inv.completed_at AS invocation_completed_at,
       d.invocation_id,d.invocation_created_at,d.replay_generation,
       ((h.invocation_id IS NULL AND r.state='enqueued' AND d.routing_state='enqueued'
         AND d.terminal_state IN ('failed','dead_lettered') AND inv.state IN ('failed','dead_letter')
         AND inv.outcome IS DISTINCT FROM 'uncertain' AND inv.work_policy_name IS NULL
         AND inv.queue_binding_id IS NULL AND inv.queue_name='' AND inv.environment_id IS NULL
         AND NOT EXISTS (SELECT 1 FROM customer_operation_executions e WHERE e.invocation_id=inv.id)) IS TRUE)::boolean AS can_retry_handler,
       h.invocation_id AS handler_replay_id,h.recorded_at AS handler_replay_recorded_at,h.completed_at AS handler_replay_completed_at,
       coalesce(h.terminal_state,'')::text AS handler_replay_terminal_state,
       coalesce(h.terminal_attempts,0)::integer AS handler_replay_terminal_attempts,
       coalesce(child.state,'')::text AS handler_replay_state,coalesce(child.outcome,'')::text AS handler_replay_outcome,
       coalesce(child.attempts,0)::integer AS handler_replay_attempts,child.completed_at AS handler_replay_live_completed_at
FROM release_event_routing_retry_batches b
JOIN release_event_routing_retry_batch_items i ON i.batch_id=b.id
LEFT JOIN release_event_routing_retry_batch_deliveries d ON d.batch_id=i.batch_id AND d.position=i.position
LEFT JOIN release_event_routing_retry_batch_handler_replays h ON h.batch_id=d.batch_id AND h.position=d.position
LEFT JOIN event_replay_jobs job ON job.id=d.job_id AND (d.routing_state='pending' OR (h.invocation_id IS NULL AND d.terminal_state IN ('failed','dead_lettered')))
LEFT JOIN event_fanout_outbox o ON o.id=d.outbox_id AND o.created_at=d.accepted_at AND o.account_id=job.account_id
LEFT JOIN event_fanout_recipients r ON r.outbox_id=o.id AND r.backfill_job_id=job.id AND r.app_id=job.app_id
    AND r.subscription_id=job.subscription_id::text AND r.generation=d.routing_generation
LEFT JOIN invocations inv ON inv.id=d.invocation_id AND inv.created_at=d.invocation_created_at
    AND inv.replay_generation=d.replay_generation AND (d.terminal_state IS NULL OR r.state='enqueued')
LEFT JOIN invocations child ON child.id=h.invocation_id AND child.created_at=h.invocation_created_at
    AND child.replay_generation=h.replay_generation AND h.terminal_state IS NULL
WHERE b.incident_id=sqlc.arg(incident_id)::uuid AND b.id=sqlc.arg(batch_id)::uuid ORDER BY i.position;

-- name: LockReleaseEventRoutingRetryBatchHandlerReceipt :one
SELECT h.invocation_id AS handler_replay_id
FROM release_event_routing_retry_batches b
JOIN release_event_routing_retry_batch_deliveries d ON d.batch_id=b.id
JOIN release_event_routing_recoveries recovery ON recovery.job_id=d.job_id AND recovery.incident_id=b.incident_id
JOIN event_replay_jobs job ON job.id=d.job_id AND job.account_id=sqlc.arg(account_id)::uuid AND job.app_id=sqlc.arg(subscriber_id)::uuid
JOIN apps subscriber ON subscriber.id=job.app_id AND subscriber.status<>'deleted'
    AND subscriber.org_id IS NOT DISTINCT FROM sqlc.narg(publisher_org_id)::uuid
JOIN event_fanout_outbox o ON o.id=d.outbox_id AND o.account_id=job.account_id AND o.created_at=d.accepted_at
JOIN event_fanout_recipients r ON r.outbox_id=o.id AND r.backfill_job_id=job.id AND r.app_id=job.app_id
    AND r.subscription_id=job.subscription_id::text AND r.generation=d.routing_generation AND r.state='enqueued'
LEFT JOIN release_event_routing_retry_batch_handler_replays h ON h.batch_id=d.batch_id AND h.position=d.position
WHERE b.id=sqlc.arg(batch_id)::uuid AND b.incident_id=sqlc.arg(incident_id)::uuid AND d.position=sqlc.arg(position)::integer
    AND d.accepted_at=sqlc.arg(accepted_at)::timestamptz AND d.routing_generation=sqlc.arg(routing_generation)::bigint
    AND (sqlc.narg(invocation_id)::uuid IS NULL OR (d.invocation_id=sqlc.narg(invocation_id)::uuid
        AND d.invocation_created_at=sqlc.arg(invocation_created_at)::timestamptz AND d.replay_generation=sqlc.arg(replay_generation)::bigint))
    AND d.routing_state='enqueued'
    AND d.terminal_state IN ('failed','dead_lettered')
FOR SHARE OF o,r;

-- name: LinkReleaseEventRoutingRetryBatchHandlerReplay :execrows
WITH child AS MATERIALIZED (
    SELECT inv.* FROM invocations inv
    WHERE inv.id=sqlc.arg(invocation_id)::uuid AND inv.created_at=sqlc.arg(invocation_created_at)::timestamptz
        AND inv.replay_generation=sqlc.arg(replay_generation)::bigint
    FOR SHARE OF inv
)
INSERT INTO release_event_routing_retry_batch_handler_replays(batch_id,position,invocation_id,invocation_created_at,replay_generation)
SELECT sqlc.arg(batch_id)::uuid,sqlc.arg(position)::integer,id,created_at,replay_generation FROM child;

-- name: CaptureReleaseEventRoutingRetryBatchHandlerReplay :exec
SELECT capture_release_event_retry_batch_execution(inv) FROM invocations inv
WHERE inv.id=sqlc.arg(invocation_id)::uuid AND inv.created_at=sqlc.arg(invocation_created_at)::timestamptz;

-- name: LockReleaseEventRoutingRetryBatchForCancellation :one
SELECT id FROM release_event_routing_retry_batches
WHERE incident_id=sqlc.arg(incident_id)::uuid AND id=sqlc.arg(batch_id)::uuid FOR UPDATE;

-- name: CancelRemainingReleaseEventRoutingRetryBatchItems :execrows
UPDATE release_event_routing_retry_batch_items
SET state='stopped',reason='cancelled_by_operator'
WHERE batch_id=$1 AND state IN ('pending','waiting');

-- name: RecordReleaseEventRoutingRetryBatchCancellation :exec
UPDATE release_event_routing_retry_batches
SET cancelled_at=clock_timestamp(),cancelled_by_account_id=sqlc.arg(actor_account_id)::uuid
WHERE id=sqlc.arg(batch_id)::uuid;

-- Claims with a transaction advisory lock and no row lock, like
-- NextReleaseEventRoutingDeferredRetry: the worker locks the grant, then the
-- job, then the item (LockReleaseEventRoutingRetryBatchItem). Cancellation
-- also takes the grant before the items.
-- name: ClaimReleaseEventRoutingRetryBatchItem :one
WITH due AS MATERIALIZED (
    SELECT i.batch_id,i.position,i.job_id,i.outbox_id,i.generation,i.accepted_at,b.confirmed_access,
           b.incident_id,w.app_id,w.deployment_id,a.account_id,
           ('gregale.routing-retry.batch.'||i.batch_id::text||'.'||i.position::text)::text AS claim_key
    FROM release_event_routing_retry_batch_items i
    JOIN release_event_routing_retry_batches b ON b.id=i.batch_id
    JOIN release_event_routing_incidents incident ON incident.id=b.incident_id
    JOIN release_event_windows w ON w.id=incident.window_id
    JOIN apps a ON a.id=w.app_id
    WHERE i.state IN ('pending','waiting') AND i.next_attempt_at<=sqlc.arg(now_at)::timestamptz
        AND NOT ('gregale.routing-retry.batch.'||i.batch_id::text||'.'||i.position::text)=ANY(coalesce(sqlc.arg(skip_keys)::text[],'{}'::text[]))
    ORDER BY i.next_attempt_at,i.batch_id,i.position
    LIMIT sqlc.arg(claim_window)::int
)
SELECT due.* FROM due
WHERE pg_try_advisory_xact_lock(hashtextextended(due.claim_key,0))
LIMIT 1;

-- name: LockReleaseEventRoutingRetryBatchItem :one
SELECT state,failed_attempts,contended_attempts FROM release_event_routing_retry_batch_items
WHERE batch_id=sqlc.arg(batch_id)::uuid AND position=sqlc.arg(position)::integer
    AND state IN ('pending','waiting') AND next_attempt_at<=sqlc.arg(now_at)::timestamptz
FOR UPDATE;

-- name: FinishReleaseEventRoutingRetryBatchItem :exec
UPDATE release_event_routing_retry_batch_items
SET state=sqlc.arg(state)::text,reason=sqlc.arg(reason)::text,next_attempt_at=sqlc.arg(next_attempt_at)::timestamptz,
    failed_attempts=sqlc.arg(failed_attempts)::integer,contended_attempts=sqlc.arg(contended_attempts)::integer
WHERE batch_id=sqlc.arg(batch_id)::uuid AND position=sqlc.arg(position)::integer;

-- name: StartReleaseEventRoutingRetryBatchDelivery :exec
INSERT INTO release_event_routing_retry_batch_deliveries(batch_id,position,job_id,outbox_id,accepted_at,routing_generation)
SELECT batch_id,position,job_id,outbox_id,accepted_at,generation+1
FROM release_event_routing_retry_batch_items
WHERE batch_id=sqlc.arg(batch_id)::uuid AND position=sqlc.arg(position)::integer AND state='queued';

-- name: TrackReleaseEventRoutingRetryBatchInvocation :exec
UPDATE release_event_routing_retry_batch_deliveries d
SET invocation_id=inv.id,invocation_created_at=inv.created_at,replay_generation=inv.replay_generation
FROM event_replay_jobs job
JOIN invocations inv ON inv.id=sqlc.arg(invocation_id)::uuid AND inv.app_id=job.app_id AND inv.account_id=job.account_id
    AND inv.created_at=sqlc.arg(invocation_created_at)::timestamptz
WHERE d.job_id=job.id AND job.id=sqlc.arg(job_id)::uuid AND d.outbox_id=sqlc.arg(outbox_id)::bigint
    AND d.accepted_at=sqlc.arg(accepted_at)::timestamptz AND d.routing_generation=sqlc.arg(routing_generation)::bigint
    AND d.routing_state='pending' AND d.invocation_id IS NULL;
