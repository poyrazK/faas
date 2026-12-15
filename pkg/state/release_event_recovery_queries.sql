-- name: ReleaseEventRecoveryWindow :one
SELECT failed.id, failed.opened_at, failed.closed_at,
       failed.previous_deployment_id AS restored_deployment_id, restored_intent.declared_subscription_ids
FROM release_event_windows failed
JOIN release_event_windows restored ON restored.app_id = failed.app_id
    AND restored.deployment_id = failed.replacement_deployment_id AND restored.closed_at IS NULL
    AND restored.opened_at = failed.closed_at
    AND restored.deployment_id = full_production_event_release(restored.app_id)
JOIN deployment_event_subscription_intents restored_intent ON restored_intent.deployment_id = restored.deployment_id
    AND restored_intent.status = 'activated' AND restored_intent.release_config IS NOT NULL
JOIN apps a ON a.id = failed.app_id
WHERE failed.deployment_id = sqlc.arg(deployment_id)::uuid AND failed.app_id = sqlc.arg(app_id)::uuid
  AND a.account_id = sqlc.arg(account_id)::uuid AND a.status <> 'deleted'
  AND failed.replacement_deployment_id = failed.previous_deployment_id
ORDER BY failed.opened_at DESC LIMIT 1;

-- name: ReleaseEventRecoveryTargets :many
SELECT s.*, EXISTS (SELECT 1 FROM event_subscription_work_bindings b WHERE b.subscription_id = s.id) AS work_bound
FROM event_subscriptions s
WHERE s.account_id = sqlc.arg(account_id)::uuid AND s.app_id = sqlc.arg(app_id)::uuid
  AND s.deployment_scope = '' AND s.environment_id IS NULL
  AND s.id = ANY(sqlc.arg(ids)::uuid[]) AND s.enabled
  AND s.updated_at <= sqlc.arg(restored_at)::timestamptz
ORDER BY s.source, s.type, s.id
FOR SHARE OF s;

-- name: ReleaseEventRecoveryCandidates :many
SELECT o.id, o.created_at, o.payload, o.recipient_snapshot, o.state,
       o.source, o.event_id, o.event_type, coalesce(o.schema_version, '') AS schema_version,
       EXISTS (
           SELECT 1 FROM event_fanout_recipients r
           WHERE r.outbox_id = o.id AND r.app_id = sqlc.arg(app_id)::uuid
             AND (r.subscription_id = sqlc.arg(subscription_id)::text OR r.backfill_job_id IS NOT NULL)
       ) AS recipient_exists
FROM event_fanout_outbox o
WHERE o.account_id = sqlc.arg(account_id)::uuid AND o.created_at >= sqlc.arg(from_at)::timestamptz
  AND o.created_at < sqlc.arg(until_at)::timestamptz
  AND (o.created_at, o.id) > (sqlc.arg(after_at)::timestamptz, sqlc.arg(after_id)::bigint)
  AND (cardinality(sqlc.arg(ids)::bigint[]) = 0 OR o.id = ANY(sqlc.arg(ids)::bigint[]))
  AND coalesce(o.payload->>'environmentid', '') = ''
  AND event_app_in_producer_reach(o.account_id, o.payload->>'producer', sqlc.arg(app_id)::text)
ORDER BY o.created_at, o.id LIMIT sqlc.arg(page_limit)::integer;

-- name: LockReleaseEventRecoveryReceipts :exec
SELECT id FROM event_fanout_outbox
WHERE account_id = sqlc.arg(account_id)::uuid AND id = ANY(sqlc.arg(ids)::bigint[])
ORDER BY created_at, id FOR UPDATE;

-- name: TrackReleaseEventRecoveryExecution :exec
-- Called before the admitted invocation can be claimed.
INSERT INTO release_event_recovery_executions (job_id, outbox_id, invocation_id, invocation_created_at, replay_generation)
SELECT j.id, item.outbox_id, inv.id, inv.created_at, inv.replay_generation
FROM event_replay_jobs j
JOIN event_replay_job_items item ON item.job_id = j.id AND item.outbox_id = sqlc.arg(outbox_id)::bigint
JOIN invocations inv ON inv.id = sqlc.arg(invocation_id)::uuid AND inv.app_id = j.app_id AND inv.account_id = j.account_id
WHERE j.id = sqlc.arg(job_id)::uuid AND j.release_event_window_id IS NOT NULL
ON CONFLICT (job_id, outbox_id) DO NOTHING;

-- name: ReleaseEventRecoveryJobs :many
WITH jobs AS MATERIALIZED (
    SELECT j.id, j.subscription_id, j.state, j.matched_count, j.created_at, j.completed_at, r.incident_id
    FROM release_event_windows w JOIN event_replay_jobs j ON j.release_event_window_id = w.id
    LEFT JOIN release_event_routing_recoveries r ON r.job_id = j.id
    WHERE (j.app_id = w.app_id OR EXISTS (SELECT 1 FROM release_event_routing_incidents i
        WHERE i.id = r.incident_id AND i.window_id = w.id))
    AND w.deployment_id = sqlc.arg(deployment_id)::uuid AND w.app_id = sqlc.arg(app_id)::uuid
      AND j.account_id = sqlc.arg(account_id)::uuid
    ORDER BY j.created_at DESC, j.id DESC
    LIMIT sqlc.arg(page_limit)::integer
)
SELECT j.*,
       count(*) FILTER (WHERE i.state IN ('pending','processing'))::bigint AS routing_pending,
       count(*) FILTER (WHERE i.state = 'failed')::bigint AS routing_failed,
       count(*) FILTER (WHERE i.state = 'cancelled')::bigint AS routing_cancelled,
       count(*) FILTER (WHERE i.state NOT IN ('pending','processing','failed','cancelled','enqueued'))::bigint AS routing_skipped
FROM jobs j LEFT JOIN event_replay_job_items i ON i.job_id = j.id
GROUP BY j.id, j.subscription_id, j.state, j.matched_count, j.created_at, j.completed_at, j.incident_id
ORDER BY j.created_at DESC, j.id DESC;

-- name: ReleaseEventRecoveryExecutions :many
SELECT j.id AS job_id, i.outbox_id,
       e.invocation_id, e.replay_generation,
       coalesce(e.terminal_state, '')::text AS terminal_state, coalesce(e.attempts, 0)::integer AS terminal_attempts,
       e.completed_at, e.recorded_at,
       coalesce(inv.state, '')::text AS invocation_state, coalesce(inv.outcome, '')::text AS invocation_outcome,
       coalesce(inv.attempts, 0)::integer AS invocation_attempts, inv.completed_at AS invocation_completed_at
FROM event_replay_jobs j
JOIN event_replay_job_items i ON i.job_id = j.id AND i.state = 'enqueued'
LEFT JOIN release_event_recovery_executions e ON e.job_id = i.job_id AND e.outbox_id = i.outbox_id
LEFT JOIN invocations inv ON inv.id = e.invocation_id AND inv.created_at = e.invocation_created_at
    AND inv.replay_generation = e.replay_generation AND inv.app_id = j.app_id AND inv.account_id = j.account_id
WHERE j.id = ANY(sqlc.arg(job_ids)::uuid[]) AND j.account_id = sqlc.arg(account_id)::uuid
  AND j.release_event_window_id IS NOT NULL
  AND (sqlc.narg(outbox_ids)::bigint[] IS NULL OR i.outbox_id = ANY(sqlc.narg(outbox_ids)::bigint[]));
