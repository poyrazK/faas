-- name: ReadReleaseEventRoutingRecoveryScope :one
SELECT i.id AS incident_id, w.id AS window_id, p.id AS publisher_app_id, p.org_id AS publisher_org_id, p.account_id, w.deployment_id,
       source.id AS subscriber_deployment_id, subscriber.id AS subscriber_app_id, subscriber.slug AS subscriber_slug,
       (i.resolved_at IS NOT NULL AND EXISTS (SELECT 1 FROM serving_release_event_routing_windows r WHERE r.window_id=w.id)
        AND NOT EXISTS (SELECT 1 FROM release_event_routing_incidents active WHERE active.window_id=w.id AND active.resolved_at IS NULL))::boolean AS ready
FROM release_event_routing_incidents i
JOIN release_event_windows w ON w.id=i.window_id
JOIN apps p ON p.id=w.app_id AND p.status <> 'deleted'
JOIN release_event_handler_check_subscribers s ON s.deployment_id=w.deployment_id
JOIN deployments source ON source.id=s.source_deployment_id
JOIN apps subscriber ON subscriber.id=source.app_id AND subscriber.account_id=p.account_id
    AND subscriber.org_id IS NOT DISTINCT FROM p.org_id AND subscriber.status <> 'deleted'
WHERE i.id=sqlc.arg(incident_id)::uuid AND p.account_id=sqlc.arg(account_id)::uuid
    AND p.id=sqlc.arg(app_id)::uuid AND w.deployment_id=sqlc.arg(deployment_id)::uuid;

-- name: ReadReleaseEventRoutingRecoveryJobScope :one
SELECT r.incident_id, w.deployment_id, w.app_id, p.account_id, j.subscription_id,
       j.app_id AS subscriber_app_id, j.account_id AS replay_account_id, j.release_event_window_id, j.from_at, j.cutoff_at
FROM release_event_routing_recoveries r
JOIN event_replay_jobs j ON j.id=r.job_id
LEFT JOIN release_event_routing_incidents i ON i.id=r.incident_id
LEFT JOIN release_event_windows w ON w.id=i.window_id
LEFT JOIN apps p ON p.id=w.app_id
WHERE r.job_id=sqlc.arg(job_id)::uuid;

-- name: LockReleaseEventRoutingRecoveryFence :one
SELECT revision FROM release_event_routing_fences WHERE account_id=$1 FOR SHARE;

-- name: AuthorizeReleaseEventRoutingRecoveryAdmission :exec
SELECT set_config('faas.routing_recovery_admission',
    sqlc.arg(job_id)::uuid::text || ':' || sqlc.arg(outbox_id)::bigint::text, true);

-- name: ReadReleaseEventRoutingRecoveryApproval :one
SELECT job_id FROM release_event_routing_recoveries
WHERE incident_id=sqlc.arg(incident_id)::uuid AND selection_sha256=sqlc.arg(selection_sha256)::text;

-- name: RecordReleaseEventRoutingRecoveryApproval :exec
INSERT INTO release_event_routing_recoveries(job_id,incident_id,selection_sha256)
VALUES ($1,$2,$3);

-- name: ListReleaseEventRoutingRecoveryStatusItems :many
SELECT i.job_id,i.outbox_id,i.event_source,i.event_id,i.accepted_at,i.state,i.attempts,i.failure_code,
       (o.id IS NOT NULL)::boolean AS receipt_available,(retry.generation IS NOT NULL)::boolean AS retryable,
       coalesce(retry.generation,0)::bigint AS retry_generation,
       coalesce(deferred.state,'')::text AS deferred_state,coalesce(deferred.reason,'')::text AS deferred_reason,
       coalesce(active_batch.batch_id::text,'')::text AS retry_batch_id
FROM release_event_routing_recoveries approval
JOIN event_replay_jobs j ON j.id=approval.job_id AND j.release_event_window_id=sqlc.arg(window_id)::uuid
    AND j.account_id=sqlc.arg(account_id)::uuid AND j.app_id=sqlc.arg(subscriber_app_id)::uuid
JOIN event_replay_job_items i ON i.job_id=j.id
LEFT JOIN event_fanout_outbox o ON o.id=i.outbox_id AND o.account_id=j.account_id
    AND o.source=i.event_source AND o.event_id=i.event_id AND o.created_at=i.accepted_at
LEFT JOIN LATERAL (
    SELECT recipient.generation FROM event_fanout_recipients recipient
    WHERE i.state='failed' AND i.retryable AND j.state IN ('running','completed_with_failures')
        AND recipient.outbox_id=o.id AND recipient.backfill_job_id=j.id AND recipient.app_id=j.app_id
        AND recipient.subscription_id=j.subscription_id::text AND recipient.state='failed'
        AND coalesce(event_recipient_delivery_deadline(recipient.recipient,o.created_at,'{}'::jsonb),'infinity'::timestamptz)>CURRENT_TIMESTAMP
) retry ON true
LEFT JOIN LATERAL (
    SELECT d.state,d.reason FROM release_event_routing_deferred_retries d
    WHERE d.job_id=i.job_id AND d.outbox_id=i.outbox_id ORDER BY d.generation DESC LIMIT 1
) deferred ON true
LEFT JOIN LATERAL (
    SELECT item.batch_id FROM release_event_routing_retry_batch_items item
    JOIN release_event_routing_retry_batches b ON b.id=item.batch_id AND b.incident_id=approval.incident_id
    WHERE item.job_id=i.job_id AND item.outbox_id=i.outbox_id AND item.generation=retry.generation
        AND item.state IN ('pending','waiting')
    ORDER BY b.created_at DESC,b.id DESC LIMIT 1
) active_batch ON true
WHERE approval.incident_id=sqlc.arg(incident_id)::uuid
    AND (NOT sqlc.arg(retryable_only)::boolean OR retry.generation IS NOT NULL OR deferred.state='waiting')
    AND (sqlc.narg(after_at)::timestamptz IS NULL OR (i.accepted_at,i.outbox_id,i.job_id)<
        (sqlc.narg(after_at)::timestamptz,sqlc.arg(after_outbox_id)::bigint,sqlc.arg(after_job_id)::uuid))
ORDER BY i.accepted_at DESC,i.outbox_id DESC,i.job_id DESC
LIMIT sqlc.arg(page_limit)::integer;

-- name: LockReleaseEventRoutingRetryReceipt :one
SELECT o.* FROM event_replay_job_items i
JOIN event_fanout_outbox o ON o.id=i.outbox_id AND o.account_id=sqlc.arg(account_id)::uuid
    AND o.source=i.event_source AND o.event_id=i.event_id AND o.created_at=i.accepted_at
WHERE i.job_id=sqlc.arg(job_id)::uuid AND i.outbox_id=sqlc.arg(outbox_id)::bigint
FOR UPDATE OF o;

-- A request re-arms a stopped retry, and makes a waiting one due now with the
-- new grant and fresh counts, so a retry that backed off runs again at once.
-- name: RecordReleaseEventRoutingDeferredRetry :exec
INSERT INTO release_event_routing_deferred_retries AS d (job_id,outbox_id,generation,accepted_at,confirmed_access)
SELECT i.job_id,i.outbox_id,sqlc.arg(generation)::bigint,i.accepted_at,sqlc.arg(confirmed_access)::jsonb
FROM event_replay_job_items i
JOIN event_fanout_recipients r ON r.outbox_id=i.outbox_id AND r.backfill_job_id=i.job_id
    AND r.generation=sqlc.arg(generation)::bigint AND r.state='failed'
WHERE i.job_id=sqlc.arg(job_id)::uuid AND i.outbox_id=sqlc.arg(outbox_id)::bigint
    AND i.accepted_at=sqlc.arg(accepted_at)::timestamptz AND i.state='failed' AND i.retryable
ON CONFLICT (job_id,outbox_id,generation) DO UPDATE
    SET state='waiting',reason='',next_attempt_at=clock_timestamp(),confirmed_access=excluded.confirmed_access,failed_attempts=0,contended_attempts=0
    WHERE d.state IN ('stopped','waiting');

-- name: ReadReleaseEventRoutingDeferredRetry :one
SELECT state FROM release_event_routing_deferred_retries WHERE job_id=$1 AND outbox_id=$2 AND generation=$3;

-- Routing retry workers bound every lock wait, so a wait that would outlast the
-- attempt fails while the worker can still record the attempt and back off.
-- name: SetRoutingRetryWorkerLockTimeout :exec
SELECT set_config('lock_timeout',sqlc.arg(lock_timeout)::text,true);

-- Restores the server's lock_timeout for a worker's own writes after the item
-- is locked (its outcome, a delivery start) and for wake reconciles, so only
-- the waits that contention handling covers use the short worker timeout.
-- name: ResetRoutingRetryWorkerLockTimeout :exec
SELECT set_config('lock_timeout',(SELECT reset_val FROM pg_catalog.pg_settings WHERE name='lock_timeout'),true);

-- Claims the next due retry with a transaction advisory lock, skipping ones
-- other workers hold, and takes no row lock: the worker locks the grant, then
-- the job, then the row (LockReleaseEventRoutingDeferredRetry), the order
-- every retry path uses. The materialized candidates keep their order, so the
-- outer LIMIT tries the lock on rows earliest-due first and stops at the first
-- it gets.
-- name: NextReleaseEventRoutingDeferredRetry :one
WITH due AS MATERIALIZED (
    SELECT d.job_id,d.outbox_id,d.generation,d.accepted_at,d.confirmed_access,j.account_id,w.app_id,w.deployment_id,r.incident_id,
           ('gregale.routing-retry.deferred.'||d.job_id::text||'.'||d.outbox_id::text||'.'||d.generation::text)::text AS claim_key
    FROM release_event_routing_deferred_retries d
    JOIN event_replay_jobs j ON j.id=d.job_id
    JOIN release_event_routing_recoveries r ON r.job_id=j.id
    JOIN release_event_routing_incidents i ON i.id=r.incident_id
    JOIN release_event_windows w ON w.id=i.window_id
    WHERE d.state='waiting' AND d.next_attempt_at<=sqlc.arg(now_at)::timestamptz
        AND NOT ('gregale.routing-retry.deferred.'||d.job_id::text||'.'||d.outbox_id::text||'.'||d.generation::text)=ANY(coalesce(sqlc.arg(skip_keys)::text[],'{}'::text[]))
    ORDER BY d.next_attempt_at,d.job_id,d.outbox_id,d.generation
    LIMIT sqlc.arg(claim_window)::int
)
SELECT due.* FROM due
WHERE pg_try_advisory_xact_lock(hashtextextended(due.claim_key,0))
LIMIT 1;

-- Returns what the worker acts on, so it can tell whether a request re-armed
-- the retry with a new grant after the claim.
-- name: LockReleaseEventRoutingDeferredRetry :one
SELECT failed_attempts,contended_attempts,confirmed_access,accepted_at FROM release_event_routing_deferred_retries
WHERE job_id=sqlc.arg(job_id)::uuid AND outbox_id=sqlc.arg(outbox_id)::bigint AND generation=sqlc.arg(generation)::bigint
    AND state='waiting' AND next_attempt_at<=sqlc.arg(now_at)::timestamptz
FOR UPDATE;

-- name: FinishReleaseEventRoutingDeferredRetry :exec
UPDATE release_event_routing_deferred_retries
SET state=sqlc.arg(state)::text,reason=sqlc.arg(reason)::text,next_attempt_at=sqlc.arg(next_attempt_at)::timestamptz,
    failed_attempts=sqlc.arg(failed_attempts)::integer,contended_attempts=sqlc.arg(contended_attempts)::integer
WHERE job_id=sqlc.arg(job_id)::uuid AND outbox_id=sqlc.arg(outbox_id)::bigint AND generation=sqlc.arg(generation)::bigint AND state='waiting';

-- name: LockReleaseEventRoutingRetryActor :one
SELECT id FROM accounts WHERE id=$1 AND status IN ('active','past_due') AND abuse_hold_at IS NULL FOR SHARE;

-- name: LockReleaseEventRoutingRetryOrg :one
SELECT id FROM orgs WHERE id=$1 AND status IN ('active','past_due') AND NOT deleted_pending AND abuse_hold_at IS NULL FOR SHARE;

-- name: ReadReleaseEventRoutingRecoveryReceipts :many
WITH scanned AS MATERIALIZED (
    SELECT o.id,o.created_at,o.source,o.event_id,o.event_type,o.schema_version,o.state,o.payload,o.recipient_snapshot,o.recipient_progress,
           coalesce(o.payload->>'producer' IN ('app:' || sqlc.arg(publisher_app_id)::uuid::text,
               'app:' || replace(sqlc.arg(publisher_app_id)::uuid::text,'-','')),false)::boolean AS from_publisher
    FROM event_fanout_outbox o
    WHERE o.account_id=sqlc.arg(account_id)::uuid AND o.created_at >= sqlc.arg(window_start)::timestamptz
      AND o.created_at < sqlc.arg(window_end)::timestamptz
      AND (o.created_at,o.id) < (
          coalesce(sqlc.narg(before_at)::timestamptz,sqlc.arg(window_end)::timestamptz),
          coalesce(sqlc.narg(before_id)::bigint,0))
      AND (cardinality(sqlc.arg(ids)::bigint[])=0 OR o.id=ANY(sqlc.arg(ids)::bigint[]))
    ORDER BY o.created_at DESC,o.id DESC LIMIT sqlc.arg(page_limit)::int
)
SELECT o.id,o.created_at,o.from_publisher, o.state,
       CASE WHEN o.from_publisher THEN o.source ELSE '' END::text AS source,
       CASE WHEN o.from_publisher THEN o.event_id ELSE '' END::text AS event_id,
       CASE WHEN o.from_publisher THEN o.event_type ELSE '' END::text AS event_type,
       CASE WHEN o.from_publisher THEN o.payload END::jsonb AS payload,
       CASE WHEN o.from_publisher THEN o.recipient_snapshot END::jsonb AS recipient_snapshot,
       CASE WHEN o.from_publisher THEN o.recipient_progress END::jsonb AS recipient_progress,
       CASE WHEN o.from_publisher THEN coalesce(o.schema_version,'') ELSE '' END::text AS schema_version,
       (o.from_publisher AND EXISTS (SELECT 1 FROM event_fanout_recipients r WHERE r.outbox_id=o.id
           AND r.app_id=sqlc.arg(subscriber_app_id)::uuid AND r.backfill_job_id IS NOT NULL))::boolean AS recipient_exists
FROM scanned o
ORDER BY o.created_at DESC,o.id DESC;

-- name: ReleaseEventRoutingRecoveryReceiptStillUnique :one
-- The caller holds the parent receipt lock before looking for a competing backfill.
SELECT NOT EXISTS (
    SELECT 1 FROM event_fanout_recipients
    WHERE outbox_id=sqlc.arg(outbox_id)::bigint AND app_id=sqlc.arg(app_id)::uuid
        AND backfill_job_id <> sqlc.arg(job_id)::uuid
)::boolean;

-- name: ReadReleaseEventRoutingFailureProof :one
-- Approval pins the first-generation checkpoint while holding the parent.
-- Admission checks the pinned detail and excludes prior handoff under the same lock.
SELECT h.id, h.failure_code, h.occurred_at, h.attempts, r.capacity_deferrals
FROM event_fanout_outbox o
JOIN event_fanout_recipients r ON r.outbox_id=o.id AND r.subscription_id=sqlc.arg(subscription_id)::uuid::text
    AND r.app_id=sqlc.arg(app_id)::uuid
JOIN event_fanout_history_summaries s ON s.outbox_id=r.outbox_id AND s.subscription_id=r.subscription_id AND s.app_id=r.app_id
LEFT JOIN event_replay_job_items i ON i.job_id=sqlc.narg(job_id)::uuid AND i.outbox_id=o.id
LEFT JOIN event_replay_jobs j ON j.id=i.job_id AND j.account_id=o.account_id AND j.app_id=r.app_id
JOIN event_fanout_attempt_history h ON h.id=CASE WHEN sqlc.narg(job_id)::uuid IS NULL THEN s.latest_id ELSE i.routing_failure_history_id END
    AND h.outbox_id=r.outbox_id AND h.subscription_id=r.subscription_id AND h.app_id=r.app_id
WHERE o.id=sqlc.arg(outbox_id)::bigint AND o.account_id=sqlc.arg(account_id)::uuid AND o.recipient_claims
  AND h.action='fanout_attempt' AND h.state='failed' AND h.attempts>0
  AND h.failure_code IN ('invocation_enqueue_failed','target_unavailable','target_lookup_failed')
  AND h.retry_stop_reason IN ('non_retryable','max_attempts','max_duration')
  AND h.occurred_at>=o.created_at AND h.occurred_at<coalesce(sqlc.narg(failed_before)::timestamptz,j.cutoff_at)
  AND r.receipt_position IS NULL
  AND (CASE WHEN sqlc.narg(job_id)::uuid IS NULL THEN
      o.state='delivered' AND r.backfill_job_id IS NULL AND r.state='failed' AND r.generation=1
      AND s.latest_replay_id=0 AND s.compacted_outcomes=0 AND NOT s.last_was_coalesced
      AND r.total_attempts=h.attempts
      AND o.recipient_progress->r.subscription_id->>'state'='failed'
      AND o.recipient_progress->r.subscription_id->>'retry_generation'='1'
      AND o.recipient_progress->r.subscription_id->>'attempts'=h.attempts::text
      AND o.recipient_progress->r.subscription_id->>'failure_code'=h.failure_code
      AND o.recipient_progress->r.subscription_id->>'retry_stop_reason'=h.retry_stop_reason
      AND coalesce(o.recipient_progress->r.subscription_id->>'delivery_id','')=''
      AND r.recipient=sqlc.narg(captured_recipient)::jsonb
      ELSE r.backfill_job_id=i.job_id AND r.state='processing' AND r.generation>1 AND i.state='processing' END)
  AND NOT EXISTS (SELECT 1 FROM event_fanout_attempt_history prior
      WHERE prior.outbox_id=r.outbox_id AND prior.subscription_id=r.subscription_id AND prior.state='enqueued')
  AND NOT EXISTS (SELECT 1 FROM invocations v WHERE v.id=ANY(sqlc.arg(invocation_ids)::uuid[]))
  AND NOT EXISTS (SELECT 1 FROM event_execution_roots root WHERE root.root_invocation_id=ANY(sqlc.arg(invocation_ids)::uuid[]))
  AND NOT EXISTS (SELECT 1 FROM invocation_attempt_history a WHERE a.account_id=o.account_id AND a.app_id=r.app_id
      AND a.root_invocation_id=ANY(sqlc.arg(invocation_ids)::uuid[]));

-- name: StageReleaseEventRoutingFailureItem :execrows
INSERT INTO event_replay_job_items
    (job_id,outbox_id,accepted_at,event_source,event_id,event_type,schema_version,state,routing_failure_history_id)
SELECT sqlc.arg(job_id)::uuid,o.id,o.created_at,o.source,o.event_id,o.event_type,coalesce(o.schema_version,''),'pending',
       sqlc.arg(history_id)::bigint
FROM event_fanout_outbox o WHERE o.id=sqlc.arg(outbox_id)::bigint
ON CONFLICT (job_id,outbox_id) DO NOTHING;

-- name: AttachReleaseEventRoutingFailureRecipient :execrows
-- A captured subscription keeps its original position in the receipt.
UPDATE event_fanout_recipients r
SET recipient=sqlc.arg(recipient)::jsonb, state='pending', generation=r.generation+1,
    attempts=0, generation_capacity_deferrals=0, available_at=sqlc.arg(now_at)::timestamptz,
    backfill_job_id=sqlc.arg(job_id)::uuid,
    delivery_deadline_at=event_recipient_delivery_deadline(sqlc.arg(recipient)::jsonb,o.created_at,'{}'::jsonb)
FROM event_fanout_outbox o
WHERE r.outbox_id=sqlc.arg(outbox_id)::bigint AND o.id=r.outbox_id
  AND r.subscription_id=sqlc.arg(subscription_id)::uuid::text AND r.generation=1 AND r.state='failed'
  AND r.backfill_job_id IS NULL AND r.receipt_position IS NULL;

-- name: ReadReleaseEventRoutingFailureEvidence :one
SELECT routing_failure_history_id FROM event_replay_job_items
WHERE job_id=sqlc.arg(job_id)::uuid AND outbox_id=sqlc.arg(outbox_id)::bigint;

-- name: AuthorizeReleaseEventRoutingFailureAdmission :exec
SELECT set_config('faas.routing_recovery_failure_admission',
    sqlc.arg(job_id)::uuid::text || ':' || sqlc.arg(outbox_id)::bigint::text || ':' || sqlc.arg(history_id)::bigint::text,true);

-- name: ReadReleaseEventRoutingRecoveryReceipt :one
-- Resolve one publisher receipt through the account/source/event identity index.
SELECT o.id,o.created_at,true::boolean AS from_publisher,o.state,
       o.source,o.event_id,o.event_type,o.payload,o.recipient_snapshot,o.recipient_progress,
       coalesce(o.schema_version,'')::text AS schema_version,
       EXISTS (SELECT 1 FROM event_fanout_recipients r WHERE r.outbox_id=o.id
           AND r.app_id=sqlc.arg(subscriber_app_id)::uuid AND r.backfill_job_id IS NOT NULL) AS recipient_exists
FROM event_fanout_outbox o
WHERE o.account_id=sqlc.arg(account_id)::uuid AND o.source=sqlc.arg(event_source)::text
  AND o.event_id=sqlc.arg(event_id)::text
  AND o.created_at >= sqlc.arg(window_start)::timestamptz AND o.created_at < sqlc.arg(window_end)::timestamptz
  AND o.payload->>'producer' IN ('app:' || sqlc.arg(publisher_app_id)::uuid::text,
      'app:' || replace(sqlc.arg(publisher_app_id)::uuid::text,'-',''));
