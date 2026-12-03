-- name: ReadReleaseEventRoutingImpactBaseline :one
SELECT i.id, i.opened_at, i.last_healthy_at, i.code, i.subscription_id AS drift_subscription_id, w.opened_at AS release_opened_at,
       least(coalesce(i.resolved_at, transaction_timestamp()), w.closed_at,
           CASE WHEN d.serving_ended_at >= w.opened_at THEN d.serving_ended_at END)::timestamptz AS window_end,
       transaction_timestamp()::timestamptz AS observed_at,
       CASE WHEN subscriber_owner.account_id = a.account_id THEN subscriber.app_id END::uuid AS subscriber_app_id,
       s.subscriber_subscriptions,
       ARRAY(SELECT DISTINCT h.subscription_sha256 FROM release_event_handler_check_fixtures f
           JOIN release_event_handler_check_hops h ON h.fixture_invocation_id = f.invocation_id
           WHERE f.deployment_id = w.deployment_id ORDER BY h.subscription_sha256)::text[] AS tested_subscriptions
FROM release_event_routing_incidents i
JOIN release_event_windows w ON w.id = i.window_id
JOIN deployments d ON d.id = w.deployment_id AND d.app_id = w.app_id
JOIN apps a ON a.id = w.app_id AND a.status <> 'deleted'
LEFT JOIN release_event_handler_check_subscribers s ON s.deployment_id = w.deployment_id
LEFT JOIN deployments subscriber ON subscriber.id = s.source_deployment_id
LEFT JOIN apps subscriber_owner ON subscriber_owner.id = subscriber.app_id
WHERE i.id = sqlc.arg(incident_id)::uuid AND w.deployment_id = sqlc.arg(deployment_id)::uuid
  AND a.id = sqlc.arg(app_id)::uuid AND a.account_id = sqlc.arg(account_id)::uuid;

-- name: ReadReleaseEventRoutingImpactReceipts :many
-- Walk a bounded slice of the account's acceptance index. Return payload
-- and recipient evidence only for the exact app-stamped publisher.
WITH scanned AS MATERIALIZED (
    SELECT o.id, o.created_at, o.source, o.event_id, o.event_type, o.payload, o.recipient_snapshot, o.recipient_progress,
           coalesce(o.payload->>'producer' IN ('app:' || sqlc.arg(app_id)::uuid::text,
               'app:' || replace(sqlc.arg(app_id)::uuid::text, '-', '')),false)::boolean AS from_publisher
    FROM event_fanout_outbox o
    WHERE o.account_id = sqlc.arg(account_id)::uuid AND o.created_at >= sqlc.arg(window_start)::timestamptz
      AND o.created_at < sqlc.arg(window_end)::timestamptz
      AND coalesce(o.payload->>'environmentid', '') = ''
    ORDER BY o.created_at DESC, o.id DESC LIMIT sqlc.arg(receipt_limit)::int
)
SELECT id, created_at, from_publisher, CASE WHEN from_publisher THEN source ELSE '' END::text AS source,
       CASE WHEN from_publisher THEN event_id ELSE '' END::text AS event_id,
       CASE WHEN from_publisher THEN event_type ELSE '' END::text AS event_type,
       CASE WHEN from_publisher THEN payload END::jsonb AS payload,
       CASE WHEN from_publisher THEN recipient_snapshot END::jsonb AS recipient_snapshot,
       CASE WHEN from_publisher THEN recipient_progress END::jsonb AS recipient_progress
FROM scanned ORDER BY created_at DESC, id DESC;

-- name: ReadReleaseEventRoutingImpactDeliveryProof :many
-- Bind completion to the original receipt and its exact captured recipient.
-- A recovered routing generation or application replay is separate activity.
SELECT e.outbox_id::bigint AS outbox_id, e.subscription_id::text AS subscription_id,
       CASE
           WHEN recovered.routing_failure_history_id IS NOT NULL THEN coalesce(failure.state,'unknown')
           WHEN coalesce(f.state,o.recipient_progress -> e.subscription_id ->> 'state')='failed'
                AND failure.id IS NULL THEN 'unknown'
           ELSE coalesce(f.state,o.recipient_progress -> e.subscription_id ->> 'state','pending')
       END::text AS routing_state,
       (recovered.routing_failure_history_id IS NOT NULL AND failure.id IS NOT NULL
        OR (coalesce(f.generation,1)=1 AND f.backfill_job_id IS NULL AND f.receipt_position IS NULL
            AND NOT EXISTS (SELECT 1 FROM event_fanout_attempt_history h
                WHERE h.outbox_id=e.outbox_id AND h.subscription_id=e.subscription_id AND h.action='operator_replay'))
       )::bool AS original_route,
       (recovered.routing_failure_history_id IS NULL AND EXISTS (SELECT 1 FROM event_execution_roots r
          JOIN event_execution_outcomes x ON x.invocation_id=r.root_invocation_id AND x.invocation_created_at=r.root_created_at
             AND x.root_invocation_id=r.root_invocation_id AND x.root_created_at=r.root_created_at
             AND x.account_id=r.account_id AND x.app_id=r.app_id AND x.subscription_id=r.subscription_id
          WHERE r.root_invocation_id=e.invocation_id AND r.outbox_id=o.id AND r.accepted_at=o.created_at
            AND r.account_id=o.account_id AND r.app_id=e.app_id AND r.subscription_id::text=e.subscription_id
            AND x.kind='completion' AND x.replay_generation=0 AND x.outcome='succeeded'
       ))::boolean AS original_success,
       (coalesce(f.state,o.recipient_progress -> e.subscription_id ->> 'state','pending')='enqueued' AND EXISTS (
           SELECT 1 FROM event_execution_roots r JOIN invocations v
               ON v.id=r.root_invocation_id AND v.created_at=r.root_created_at
               AND v.account_id=r.account_id AND v.app_id=r.app_id
           WHERE r.root_invocation_id=e.invocation_id AND r.outbox_id=o.id AND r.accepted_at=o.created_at
             AND r.account_id=o.account_id AND r.app_id=e.app_id AND r.subscription_id::text=e.subscription_id
             AND v.replay_generation=0 AND v.state IN ('pending','dispatching')
       ))::boolean AS handler_pending
FROM ROWS FROM (unnest(sqlc.arg(outbox_ids)::bigint[]), unnest(sqlc.arg(subscription_ids)::text[]),
                unnest(sqlc.arg(app_ids)::uuid[]), unnest(sqlc.arg(invocation_ids)::uuid[]))
    AS e(outbox_id,subscription_id,app_id,invocation_id)
JOIN event_fanout_outbox o ON o.id=e.outbox_id AND o.account_id=sqlc.arg(account_id)::uuid
LEFT JOIN event_fanout_recipients f ON f.outbox_id=e.outbox_id AND f.subscription_id=e.subscription_id
LEFT JOIN event_replay_job_items recovered ON recovered.job_id=f.backfill_job_id AND recovered.outbox_id=e.outbox_id
LEFT JOIN event_fanout_history_summaries summary ON summary.outbox_id=e.outbox_id
    AND summary.subscription_id=e.subscription_id AND summary.app_id=e.app_id
LEFT JOIN event_fanout_attempt_history failure ON failure.id=coalesce(recovered.routing_failure_history_id,summary.latest_id)
    AND failure.outbox_id=e.outbox_id AND failure.subscription_id=e.subscription_id AND failure.app_id=e.app_id
    AND failure.action='fanout_attempt' AND failure.state='failed';
