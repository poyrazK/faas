-- name: EventReceiptMetadata :one
SELECT o.id, o.account_id, o.source, o.event_id, o.event_type,
       coalesce(o.payload->>'accountid', o.payload->>'account_id', o.account_id::text)::text AS invocation_account_id,
       coalesce(o.payload->>'appid','')::text AS app_id,
       coalesce(o.payload->>'platformtenantid','')::text AS platform_tenant_id,
       coalesce(o.payload->>'tenanteventid','')::text AS client_event_id,
       coalesce(o.schema_version, '')::text AS schema_version, o.created_at, o.delivered_at,
       o.state, o.recipient_claims, (o.recipient_snapshot IS NOT NULL)::boolean AS snapshot_captured,
       jsonb_array_length(coalesce(o.recipient_snapshot, '[]'::jsonb))::integer AS recipient_count,
       coalesce((SELECT jsonb_object_agg(counts.state, counts.n) FROM (
           SELECT coalesce(r.state, o.recipient_progress -> (s.recipient->>'id') ->>'state', 'pending') AS state, count(*) AS n
           FROM jsonb_array_elements(coalesce(o.recipient_snapshot, '[]'::jsonb)) s(recipient)
           LEFT JOIN event_fanout_recipients r ON r.outbox_id=o.id AND r.subscription_id=s.recipient->>'id'
           GROUP BY 1
       ) counts), '{}'::jsonb)::jsonb AS routing_summary,
       (SELECT count(*) FROM event_fanout_recipients r WHERE r.outbox_id=o.id AND r.receipt_position IS NOT NULL)::bigint AS backfill_recipient_count,
       coalesce((SELECT jsonb_object_agg(counts.state, counts.n) FROM (
           SELECT r.state, count(*) AS n FROM event_fanout_recipients r
           WHERE r.outbox_id=o.id AND r.receipt_position IS NOT NULL GROUP BY r.state
       ) counts), '{}'::jsonb)::jsonb AS backfill_routing_summary
FROM event_fanout_outbox o
WHERE o.account_id=sqlc.arg(account_id)::uuid AND o.source=sqlc.arg(event_source)::text AND o.event_id=sqlc.arg(event_id)::text;

-- name: EventReceiptRecipients :many
SELECT s.position::bigint, s.recipient::jsonb,
       s.origin::text, r.backfill_job_id,
       coalesce(s.origin='acceptance' OR (j.state IN ('running','completed_with_failures') AND i.state='failed' AND i.retryable),false)::boolean AS routing_replay_available,
       coalesce(s.recipient->'workflow'->>'name','')::text AS workflow_name,
       coalesce(wer.run_id::text,'')::text AS workflow_run_id,
       coalesce(wr.status,'')::text AS workflow_run_status,
       coalesce(a.slug, '')::text AS app_slug, (a.id IS NOT NULL AND a.status <> 'deleted')::boolean AS target_available,
       coalesce(o.recipient_progress -> (s.recipient->>'id'), '{}'::jsonb)::jsonb AS progress,
       coalesce(r.state, o.recipient_progress -> (s.recipient->>'id') ->>'state', 'pending')::text AS routing_state,
       coalesce(r.total_attempts, (o.recipient_progress -> (s.recipient->>'id') ->>'attempts')::integer, 0)::integer AS routing_attempts,
       coalesce(r.generation_capacity_deferrals,0)::integer AS generation_capacity_deferrals,
       coalesce(r.generation, 0)::bigint AS generation, coalesce(r.attempts, 0)::integer AS generation_attempts,
       CASE WHEN coalesce(r.state, o.recipient_progress -> (s.recipient->>'id') ->>'state', 'pending')='pending'
            THEN CASE WHEN o.recipient_claims THEN r.available_at ELSE coalesce((o.recipient_progress -> (s.recipient->>'id')->>'next_attempt_at')::timestamptz,CASE WHEN o.state='pending' THEN o.available_at END) END END::timestamptz AS next_attempt_at,
       r.lease_until,
       (SELECT count(*) FROM event_fanout_attempt_history h WHERE h.outbox_id=o.id AND h.subscription_id=s.recipient->>'id' AND h.action='operator_replay')::bigint AS replay_count,
       (SELECT max(h.occurred_at) FROM event_fanout_attempt_history h WHERE h.outbox_id=o.id AND h.subscription_id=s.recipient->>'id' AND h.action='operator_replay')::timestamptz AS last_replayed_at
FROM event_fanout_outbox o
CROSS JOIN LATERAL (
    SELECT captured.recipient, captured.position, 'acceptance'::text AS origin
    FROM jsonb_array_elements(coalesce(o.recipient_snapshot, '[]'::jsonb)) WITH ORDINALITY captured(recipient, position)
    UNION ALL
    SELECT added.recipient, added.receipt_position, 'backfill'::text
    FROM event_fanout_recipients added WHERE added.outbox_id=o.id AND added.receipt_position IS NOT NULL
) s
LEFT JOIN event_fanout_recipients r ON r.outbox_id=o.id AND r.subscription_id=s.recipient->>'id'
LEFT JOIN event_replay_jobs j ON j.id=r.backfill_job_id AND j.account_id=o.account_id AND j.app_id=r.app_id AND j.subscription_id::text=r.subscription_id
LEFT JOIN event_replay_job_items i ON i.job_id=j.id AND i.outbox_id=o.id
LEFT JOIN apps a ON a.id=(s.recipient->>'app_id')::uuid AND a.account_id=o.account_id
LEFT JOIN workflow_event_receipts wer ON wer.outbox_id=o.id AND wer.recipient_id::text=s.recipient->>'id'
LEFT JOIN workflow_runs wr ON wr.id=wer.run_id
WHERE o.id=sqlc.arg(outbox_id)::bigint AND o.account_id=sqlc.arg(account_id)::uuid AND s.position > sqlc.arg(after_position)::bigint
ORDER BY s.position LIMIT sqlc.arg(page_limit)::integer;

-- name: EventReceiptInvocations :many
SELECT i.id, i.app_id, i.state, i.attempts, i.replay_generation, coalesce(i.last_error, '')::text AS last_error,
       i.due_at, i.created_at, i.completed_at, coalesce(i.work_policy_name, '')::text AS work_policy_name,
       i.queue_binding_id, i.work_expires_at, i.start_deadline_at, d.id AS dead_letter_id,
       EXISTS (SELECT 1 FROM invocation_keyed_replays r WHERE r.parent_invocation_id=i.id) AS keyed_replay_created,
       EXISTS (SELECT 1 FROM invocation_plain_replays r WHERE r.parent_invocation_id=i.id) AS plain_replay_created
FROM invocations i JOIN apps a ON a.id=i.app_id AND a.account_id=i.account_id
LEFT JOIN production_dead_letter_events d ON d.source='invocation' AND d.source_id=i.id
  AND d.account_id=i.account_id AND d.app_id=i.app_id AND d.replayed_at IS NULL
WHERE i.account_id=sqlc.arg(account_id)::uuid AND i.id=ANY(sqlc.arg(invocation_ids)::uuid[])
  AND i.created_at >= sqlc.arg(accepted_at)::timestamptz;

-- name: EventReceiptCancellations :many
SELECT c.id, c.app_id, c.cancelled_count, c.created_at
FROM invocation_work_cancellations c JOIN apps a ON a.id=c.app_id
WHERE a.account_id=sqlc.arg(account_id)::uuid AND c.id=ANY(sqlc.arg(invocation_ids)::uuid[])
  AND c.created_at >= sqlc.arg(accepted_at)::timestamptz;

-- name: EventReceiptAcceptedAt :one
SELECT created_at FROM event_fanout_outbox
WHERE account_id=sqlc.arg(account_id)::uuid AND source=sqlc.arg(event_source)::text AND event_id=sqlc.arg(event_id)::text;

-- name: EventReceiptReplaySummaries :many
SELECT roots.id::uuid AS root_id, latest.* FROM unnest(sqlc.arg(invocation_ids)::uuid[]) roots(id)
CROSS JOIN LATERAL (
  SELECT i.id, i.app_id, i.state, i.attempts, i.replay_generation, i.replayed_from_invocation_id,
         coalesce(i.last_error, '')::text AS last_error, i.due_at, i.created_at, i.completed_at,
         coalesce(i.work_policy_name, '')::text AS work_policy_name, i.queue_binding_id, i.work_expires_at, i.start_deadline_at, d.id AS dead_letter_id,
         EXISTS (SELECT 1 FROM invocation_keyed_replays r WHERE r.parent_invocation_id=i.id) AS keyed_replay_created,
         EXISTS (SELECT 1 FROM invocation_plain_replays r WHERE r.parent_invocation_id=i.id) AS plain_replay_created,
         count(*) OVER ()::bigint AS retained_replay_count
  FROM invocations i JOIN apps a ON a.id=i.app_id AND a.account_id=i.account_id
  LEFT JOIN production_dead_letter_events d ON d.source='invocation' AND d.source_id=i.id
    AND d.account_id=i.account_id AND d.app_id=i.app_id AND d.replayed_at IS NULL
  WHERE i.account_id=sqlc.arg(account_id)::uuid AND i.replay_root_invocation_id=roots.id
    AND i.replay_root_created_at >= sqlc.arg(accepted_at)::timestamptz
  ORDER BY i.created_at DESC, i.id DESC LIMIT 1
) latest;

-- name: EventReceiptReplayTarget :one
SELECT a.id AS app_id,
       coalesce(o.recipient_progress -> (s.recipient->>'id') ->> 'delivery_id', '')::text AS delivery_id
FROM event_fanout_outbox o
CROSS JOIN LATERAL (
    SELECT recipient FROM jsonb_array_elements(coalesce(o.recipient_snapshot, '[]'::jsonb)) captured(recipient)
    UNION ALL
    SELECT recipient FROM event_fanout_recipients added WHERE added.outbox_id=o.id AND added.receipt_position IS NOT NULL
) s
JOIN apps a ON a.id=(s.recipient->>'app_id')::uuid AND a.account_id=o.account_id
WHERE o.id=sqlc.arg(outbox_id)::bigint AND o.account_id=sqlc.arg(account_id)::uuid
  AND s.recipient->>'id'=sqlc.arg(subscription_id)::text;

-- name: EventReceiptReplayHistory :many
SELECT i.id, i.state, i.attempts, i.replay_generation, i.replayed_from_invocation_id,
       coalesce(i.last_error, '')::text AS last_error, i.due_at, i.created_at, i.completed_at
FROM invocations i JOIN apps a ON a.id=i.app_id AND a.account_id=i.account_id
WHERE i.account_id=sqlc.arg(account_id)::uuid AND i.app_id=sqlc.arg(app_id)::uuid
  AND i.replay_root_invocation_id=sqlc.arg(root_invocation_id)::uuid
  AND i.replay_root_created_at >= sqlc.arg(accepted_at)::timestamptz
  AND (sqlc.narg(after_created_at)::timestamptz IS NULL OR
       (i.created_at, i.id)<(sqlc.narg(after_created_at)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY i.created_at DESC, i.id DESC LIMIT sqlc.arg(page_limit)::integer;

-- name: EventStorageAccountPlan :one
SELECT plan FROM accounts WHERE id=sqlc.arg(account_id)::uuid FOR SHARE;

-- name: EventStorageLockAccount :exec
INSERT INTO event_storage_admission(account_id) VALUES(sqlc.arg(account_id)::uuid)
ON CONFLICT(account_id) DO UPDATE SET account_id=excluded.account_id;

-- name: EventStorageIdentity :one
SELECT (event_type=sqlc.arg(event_type)::text AND coalesce(schema_version,'')=sqlc.arg(schema_version)::text
        AND event_data=sqlc.arg(event_data)::jsonb)::boolean AS content_matches
FROM event_fanout_outbox
WHERE account_id=sqlc.arg(account_id)::uuid AND source=sqlc.arg(source)::text AND event_id=sqlc.arg(event_id)::text
FOR SHARE;

-- name: EventStorageUsage :one
-- ADR-20261023215834: the trigger-kept counts, not a scan of every
-- retained receipt under the account's admission lock.
SELECT coalesce(max(retained_events),0)::bigint AS retained_events, coalesce(max(retained_bytes),0)::bigint AS retained_bytes
FROM event_receipt_usage WHERE account_id=sqlc.arg(account_id)::uuid;

-- name: EventStoragePublicUsage :one
-- Pending receipts are read through the pending and lease indexes, so the
-- account's settled history is not scanned.
SELECT a.plan, coalesce(r.retained_events,0)::bigint AS retained_events,
       coalesce(r.retained_bytes,0)::bigint AS retained_bytes, coalesce(u.pending_events,0)::bigint AS pending_events,
       u.oldest_pending_at::timestamptz AS oldest_pending_at
FROM accounts a
LEFT JOIN event_receipt_usage r ON r.account_id=a.id
LEFT JOIN LATERAL (
    SELECT count(*)::bigint AS pending_events, min(o.created_at) AS oldest_pending_at
    FROM event_fanout_outbox o WHERE o.account_id=a.id AND o.customer_storage_bytes>0
     AND (o.state='pending' OR o.state='processing')
) u ON true WHERE a.id=sqlc.arg(account_id)::uuid;

-- name: EventStorageAppend :exec
INSERT INTO events(actor,kind,subject,data,trace_id,at)
VALUES(sqlc.arg(actor)::text,'event.published',sqlc.arg(account_id)::uuid,sqlc.arg(payload)::jsonb,
       sqlc.narg(trace_id)::text,coalesce(sqlc.narg(occurred_at)::timestamptz,now()));

-- name: EventStorageAcceptedCharge :one
SELECT customer_storage_bytes FROM event_fanout_outbox
WHERE account_id=sqlc.arg(account_id)::uuid AND source=sqlc.arg(source)::text AND event_id=sqlc.arg(event_id)::text;

-- name: EventBacklogRecipients :many
SELECT b.*, o.source, o.event_id, o.event_type, coalesce(a.slug,'')::text AS app_slug,
       (a.id IS NOT NULL AND a.status <> 'deleted')::boolean AS target_available, ordering.blocker AS ordering_blocker, control.reason::text AS delivery_control_reason
FROM event_routing_backlog b JOIN event_fanout_outbox o ON o.id=b.outbox_id AND o.account_id=b.account_id
LEFT JOIN apps a ON a.id=b.app_id AND a.account_id=b.account_id

LEFT JOIN LATERAL (SELECT event_recipient_order_blocker(b.outbox_id,b.subscription_id,
 (SELECT item FROM jsonb_array_elements(coalesce(o.recipient_snapshot,'[]'::jsonb)) item WHERE item->>'id'=b.subscription_id LIMIT 1),b.routing_mode='recipient') AS blocker) ordering ON b.routing_state='pending'
CROSS JOIN LATERAL (SELECT event_subscription_delivery_waiting_reason(b.account_id,b.app_id,b.subscription_id,sqlc.arg(observed_at)::timestamptz) AS reason) control
CROSS JOIN LATERAL (SELECT CASE WHEN b.routing_state='pending' AND NOT (b.routing_mode='event' AND coalesce(b.lease_until>sqlc.arg(observed_at)::timestamptz,false)) AND control.reason<>'' THEN control.reason ELSE event_backlog_waiting_reason(b.routing_state,b.capacity_scope,b.routing_mode,b.lease_until,b.next_attempt_at,b.consumer_kind,ordering.blocker,sqlc.arg(observed_at)::timestamptz) END AS reason) observation
WHERE b.account_id=sqlc.arg(account_id)::uuid AND b.accepted_at<=sqlc.arg(cutoff)::timestamptz
  AND (sqlc.narg(app_id)::uuid IS NULL OR b.app_id=sqlc.narg(app_id)::uuid)
  AND (sqlc.arg(subscription_id)::text='' OR b.subscription_id=sqlc.arg(subscription_id)::text)
  AND (sqlc.arg(consumer_kind)::text='' OR b.consumer_kind=sqlc.arg(consumer_kind)::text)
  AND (sqlc.arg(origin)::text='' OR b.origin=sqlc.arg(origin)::text)
  AND (sqlc.arg(routing_state)::text='' OR b.routing_state=sqlc.arg(routing_state)::text)
  AND (sqlc.arg(waiting_reason)::text='' OR observation.reason=sqlc.arg(waiting_reason)::text)
  AND (sqlc.arg(capacity_scope)::text='' OR b.capacity_scope=sqlc.arg(capacity_scope)::text)
  AND (sqlc.narg(after_accepted_at)::timestamptz IS NULL OR
       (b.accepted_at,b.outbox_id,b.subscription_id)>(sqlc.narg(after_accepted_at)::timestamptz,sqlc.arg(after_outbox_id)::bigint,sqlc.arg(after_subscription_id)::text))
ORDER BY b.accepted_at,b.outbox_id,b.subscription_id LIMIT sqlc.arg(page_limit)::integer;

-- name: EventBacklogConsumers :many
SELECT b.app_id,b.subscription_id,b.consumer_kind,coalesce(a.slug,'')::text AS app_slug,
       (a.id IS NOT NULL AND a.status<>'deleted')::boolean AS target_available,
       count(*)::bigint AS waiting_recipients,
       count(*) FILTER (WHERE b.routing_state='pending')::bigint AS pending_recipients,
       count(*) FILTER (WHERE b.routing_state='processing')::bigint AS processing_recipients,
       count(*) FILTER (WHERE b.capacity_scope<>'')::bigint AS capacity_waiting_recipients,
       count(*) FILTER (WHERE observation.reason='capacity_consumer')::bigint AS capacity_consumer_waiting_recipients,
       count(*) FILTER (WHERE observation.reason='capacity_app')::bigint AS capacity_app_waiting_recipients,
       count(*) FILTER (WHERE observation.reason='capacity_account')::bigint AS capacity_account_waiting_recipients,
       count(*) FILTER (WHERE observation.reason='ordering_blocked')::bigint AS ordering_waiting_recipients,
       jsonb_build_object(
        'circuit_open', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='circuit_open'),
        'circuit_probe_wait', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='circuit_probe_wait'),
        'circuit_recovery_rate_limited', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='circuit_recovery_rate_limited'),
        'subscription_paused', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='subscription_paused'),
        'subscription_rate_limited', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='subscription_rate_limited'),
        'ordering_blocked', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='ordering_blocked'),
        'capacity_consumer', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='capacity_consumer'),
        'capacity_app', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='capacity_app'),
        'capacity_account', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='capacity_account'),
        'routing_in_progress', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='routing_in_progress'),
        'receipt_processing', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='receipt_processing'),
        'retry_backoff', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='retry_backoff'),
        'workflow_routing', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='workflow_routing'),
        'ready', count(*) FILTER (WHERE b.routing_state='pending' AND observation.reason='ready')) AS pending_waiting_reasons,
       min(b.accepted_at)::timestamptz AS oldest_accepted_at
FROM event_routing_backlog b JOIN event_fanout_outbox o ON o.id=b.outbox_id AND o.account_id=b.account_id LEFT JOIN apps a ON a.id=b.app_id AND a.account_id=b.account_id

LEFT JOIN LATERAL (SELECT event_recipient_order_blocker(b.outbox_id,b.subscription_id,
 (SELECT item FROM jsonb_array_elements(coalesce(o.recipient_snapshot,'[]'::jsonb)) item WHERE item->>'id'=b.subscription_id LIMIT 1),b.routing_mode='recipient') AS blocker) ordering ON b.routing_state='pending'
CROSS JOIN LATERAL (SELECT event_subscription_delivery_waiting_reason(b.account_id,b.app_id,b.subscription_id,sqlc.arg(observed_at)::timestamptz) AS reason) control
CROSS JOIN LATERAL (SELECT CASE WHEN b.routing_state='pending' AND NOT (b.routing_mode='event' AND coalesce(b.lease_until>sqlc.arg(observed_at)::timestamptz,false)) AND control.reason<>'' THEN control.reason ELSE event_backlog_waiting_reason(b.routing_state,b.capacity_scope,b.routing_mode,b.lease_until,b.next_attempt_at,b.consumer_kind,ordering.blocker,sqlc.arg(observed_at)::timestamptz) END AS reason) observation
WHERE b.account_id=sqlc.arg(account_id)::uuid AND b.accepted_at<=sqlc.arg(cutoff)::timestamptz
  AND (sqlc.narg(app_id)::uuid IS NULL OR b.app_id=sqlc.narg(app_id)::uuid)
  AND (sqlc.arg(subscription_id)::text='' OR b.subscription_id=sqlc.arg(subscription_id)::text)
  AND (sqlc.arg(consumer_kind)::text='' OR b.consumer_kind=sqlc.arg(consumer_kind)::text)
  AND (sqlc.arg(origin)::text='' OR b.origin=sqlc.arg(origin)::text)
  AND (sqlc.arg(routing_state)::text='' OR b.routing_state=sqlc.arg(routing_state)::text)
  AND (sqlc.arg(waiting_reason)::text='' OR observation.reason=sqlc.arg(waiting_reason)::text)
  AND (sqlc.arg(capacity_scope)::text='' OR b.capacity_scope=sqlc.arg(capacity_scope)::text)
  AND (sqlc.narg(after_app_id)::uuid IS NULL OR (b.app_id,b.subscription_id)>(sqlc.narg(after_app_id)::uuid,sqlc.arg(after_subscription_id)::text)
       OR ((b.app_id,b.subscription_id)=(sqlc.narg(after_app_id)::uuid,sqlc.arg(after_subscription_id)::text)
           AND sqlc.arg(after_consumer_kind)::text<>'' AND b.consumer_kind>sqlc.arg(after_consumer_kind)::text))
GROUP BY b.app_id,b.subscription_id,b.consumer_kind,a.id,a.slug,a.status
ORDER BY b.app_id,b.subscription_id,b.consumer_kind LIMIT sqlc.arg(page_limit)::integer;

-- name: EventBacklogUnattributed :one
SELECT count(*)::bigint FROM event_fanout_outbox
WHERE account_id=sqlc.arg(account_id)::uuid AND created_at<=sqlc.arg(cutoff)::timestamptz
  AND recipient_snapshot IS NULL AND state IN ('pending','processing');

-- name: EventRecipientBlockerTarget :one
SELECT o.id, o.created_at, (o.recipient_snapshot IS NOT NULL)::boolean AS snapshot_captured,
       (target.recipient IS NOT NULL)::boolean AS recipient_found,
       coalesce(target.recipient->>'app_id','')::text AS app_id,
       CASE WHEN target.origin='backfill' OR o.recipient_claims
            THEN coalesce(r.state,o.recipient_progress->(target.recipient->>'id')->>'state','pending')
            ELSE coalesce(o.recipient_progress->(target.recipient->>'id')->>'state','pending') END::text AS routing_state
FROM event_fanout_outbox o
LEFT JOIN LATERAL (
 SELECT captured.recipient, 'acceptance'::text AS origin
 FROM jsonb_array_elements(coalesce(o.recipient_snapshot,'[]'::jsonb)) captured(recipient)
 WHERE captured.recipient->>'id'=sqlc.arg(subscription_id)::text
 UNION ALL
 SELECT added.recipient,'backfill'::text FROM event_fanout_recipients added
 WHERE added.outbox_id=o.id AND added.subscription_id=sqlc.arg(subscription_id)::text AND added.receipt_position IS NOT NULL
) target ON true
LEFT JOIN event_fanout_recipients r ON r.outbox_id=o.id AND r.subscription_id=sqlc.arg(subscription_id)::text
WHERE o.account_id=sqlc.arg(account_id)::uuid AND o.source=sqlc.arg(event_source)::text AND o.event_id=sqlc.arg(event_id)::text;

-- name: EventRecipientBlockerWaiting :many
SELECT b.*, o.source, o.event_id, o.event_type, coalesce(a.slug,'')::text AS app_slug,
       (a.id IS NOT NULL AND a.status <> 'deleted')::boolean AS target_available, ordering.blocker AS ordering_blocker, control.reason::text AS delivery_control_reason
FROM event_routing_backlog b JOIN event_fanout_outbox o ON o.id=b.outbox_id AND o.account_id=b.account_id
LEFT JOIN apps a ON a.id=b.app_id AND a.account_id=b.account_id

LEFT JOIN LATERAL (SELECT event_recipient_order_blocker(b.outbox_id,b.subscription_id,
 (SELECT item FROM jsonb_array_elements(coalesce(o.recipient_snapshot,'[]'::jsonb)) item WHERE item->>'id'=b.subscription_id LIMIT 1),b.routing_mode='recipient') AS blocker) ordering ON b.routing_state='pending'
CROSS JOIN LATERAL (SELECT event_subscription_delivery_waiting_reason(b.account_id,b.app_id,b.subscription_id,sqlc.arg(observed_at)::timestamptz) AS reason) control
CROSS JOIN LATERAL (SELECT CASE WHEN b.routing_state='pending' AND NOT (b.routing_mode='event' AND coalesce(b.lease_until>sqlc.arg(observed_at)::timestamptz,false)) AND control.reason<>'' THEN control.reason ELSE event_backlog_waiting_reason(b.routing_state,b.capacity_scope,b.routing_mode,b.lease_until,b.next_attempt_at,b.consumer_kind,ordering.blocker,sqlc.arg(observed_at)::timestamptz) END AS reason) observation
WHERE b.account_id=sqlc.arg(account_id)::uuid AND b.outbox_id=sqlc.arg(outbox_id)::bigint
 AND b.subscription_id=sqlc.arg(subscription_id)::text;

-- name: EventReceiptScope :one
-- The producer and each recipient's app, for company access on the account
-- routes (ADR-20261025211616).
SELECT o.id AS outbox_id, coalesce(o.payload->>'producer', '')::text AS producer,
       coalesce((SELECT jsonb_object_agg(s.recipient->>'id', s.recipient->>'app_id') FROM (
           SELECT captured.recipient FROM jsonb_array_elements(coalesce(o.recipient_snapshot, '[]'::jsonb)) captured(recipient)
           UNION ALL
           SELECT added.recipient FROM event_fanout_recipients added WHERE added.outbox_id=o.id AND added.receipt_position IS NOT NULL
       ) s), '{}'::jsonb)::jsonb AS recipient_apps
FROM event_fanout_outbox o
WHERE o.account_id=sqlc.arg(account_id)::uuid AND o.source=sqlc.arg(event_source)::text AND o.event_id=sqlc.arg(event_id)::text;
