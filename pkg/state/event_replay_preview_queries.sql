-- name: EventReplayPreviewTarget :one
SELECT s.*, a.slug AS app_slug,
       EXISTS (SELECT 1 FROM event_subscription_work_bindings b WHERE b.subscription_id=s.id) AS work_bound
FROM event_subscriptions s JOIN apps a ON a.id=s.app_id AND a.account_id=s.account_id
WHERE s.id=sqlc.arg(subscription_id)::uuid AND s.app_id=sqlc.arg(app_id)::uuid
  AND s.account_id=sqlc.arg(account_id)::uuid AND a.status <> 'deleted';

-- name: EventReplayPreviewEarliestRetained :one
SELECT created_at FROM event_fanout_outbox WHERE account_id=sqlc.arg(account_id)::uuid
ORDER BY created_at, id LIMIT 1;

-- name: EventReplayPreviewCandidates :many
SELECT o.id, o.created_at, o.payload,
       CASE WHEN o.recipient_snapshot IS NULL THEN 'unknown'
            WHEN EXISTS (SELECT 1 FROM jsonb_array_elements(o.recipient_snapshot) s(recipient)
                         WHERE s.recipient->>'id'=sqlc.arg(subscription_id)::text
                           AND s.recipient->>'app_id'=sqlc.arg(app_id)::text)
            THEN 'captured' ELSE 'not_captured' END::text AS original_recipient
FROM event_fanout_outbox o
WHERE o.account_id=sqlc.arg(account_id)::uuid
  AND o.created_at >= sqlc.arg(from_at)::timestamptz AND o.created_at < sqlc.arg(cutoff_at)::timestamptz
  AND (o.created_at,o.id) > (sqlc.arg(after_at)::timestamptz,sqlc.arg(after_id)::bigint)
  AND event_app_in_producer_reach(o.account_id, o.payload->>'producer', sqlc.arg(app_id)::text)
  -- ADR-20261104120000: a subscription replays only its environment's events.
  AND coalesce(o.payload->>'environmentid','') = sqlc.arg(environment_id)::text
ORDER BY o.created_at, o.id LIMIT sqlc.arg(page_limit)::integer;

-- name: EventRoutingImpactCandidates :many
SELECT id, created_at, payload
FROM event_fanout_outbox
WHERE account_id=sqlc.arg(account_id)::uuid
  AND created_at >= sqlc.arg(from_at)::timestamptz AND created_at < sqlc.arg(cutoff_at)::timestamptz
  AND coalesce(payload->>'environmentid', '') = ''
  AND event_app_in_producer_reach(account_id, payload->>'producer', sqlc.arg(app_id)::text)
ORDER BY created_at, id LIMIT sqlc.arg(page_limit)::integer;

-- name: LockEventLossPromotionRelease :one
SELECT i.release_config,
       (d.scope IN ('', 'default', 'production')
        AND (sqlc.arg(project_graph)::boolean OR sqlc.arg(final_canary)::boolean OR d.canary_total_steps = 0 OR d.rollout_state = 'complete')
        AND i.status IN ('staged', 'activated')
        AND (sqlc.arg(project_graph)::boolean OR d.scope = 'production' OR NOT EXISTS (
            SELECT 1 FROM deployments p WHERE p.app_id = d.app_id AND p.scope IN ('', 'default', 'production') AND p.scope <> d.scope
            AND p.status = 'live' AND p.deleted_at IS NULL AND p.traffic_percent > 0)))::boolean AS eligible
FROM deployment_event_subscription_intents i
JOIN deployments d ON d.id = i.deployment_id AND d.app_id = i.app_id
JOIN apps a ON a.id = d.app_id
WHERE d.id = sqlc.arg(deployment_id)::uuid AND a.account_id = sqlc.arg(account_id)::uuid
  AND i.release_config IS NOT NULL
  AND (sqlc.arg(explicit_policy)::boolean OR i.release_config->'event_loss_policy' IS NOT NULL)
FOR UPDATE OF i;

-- name: LockEventLossPromotionSubscriptions :many
SELECT * FROM event_subscriptions WHERE app_id = $1 AND deployment_scope = '' ORDER BY id FOR UPDATE;

-- name: WorkflowEventReplayPreviewApp :one
SELECT id, slug FROM apps
WHERE id=sqlc.arg(app_id)::uuid AND account_id=sqlc.arg(account_id)::uuid
  AND status <> 'deleted';

-- name: WorkflowEventReplayPreviewCandidates :many
SELECT o.id, o.created_at, o.source, o.event_id, o.event_type,
       coalesce(o.schema_version,'')::text AS schema_version, o.payload,
       (o.recipient_snapshot IS NOT NULL)::boolean AS snapshot_captured,
       target.recipient::jsonb AS recipient,
       coalesce(r.state, o.recipient_progress -> (target.recipient->>'id') ->>'state', 'pending')::text AS routing_state,
       (wer.outbox_id IS NOT NULL)::boolean AS admission_recorded,
       coalesce(wer.run_id::text,'')::text AS workflow_run_id,
       coalesce(wr.status,'')::text AS workflow_run_status
FROM event_fanout_outbox o
LEFT JOIN LATERAL (
    SELECT captured.recipient
    FROM jsonb_array_elements(coalesce(o.recipient_snapshot, '[]'::jsonb)) captured(recipient)
    WHERE captured.recipient->>'app_id'=sqlc.arg(app_id)::text
      AND captured.recipient->'workflow'->>'name'=sqlc.arg(workflow_name)::text
    ORDER BY captured.recipient->>'id'
    LIMIT 1
) target ON true
LEFT JOIN event_fanout_recipients r
  ON r.outbox_id=o.id AND r.subscription_id=target.recipient->>'id'
LEFT JOIN workflow_event_receipts wer
  ON wer.outbox_id=o.id AND wer.recipient_id::text=target.recipient->>'id'
LEFT JOIN workflow_runs wr ON wr.id=wer.run_id
WHERE o.account_id=sqlc.arg(account_id)::uuid
  AND o.created_at >= sqlc.arg(from_at)::timestamptz AND o.created_at < sqlc.arg(cutoff_at)::timestamptz
  AND (o.created_at,o.id) > (sqlc.arg(after_at)::timestamptz,sqlc.arg(after_id)::bigint)
  AND event_app_in_producer_reach(o.account_id, o.payload->>'producer', sqlc.arg(app_id)::text)
  -- Workflows are production's (ADR-20261104120000).
  AND coalesce(o.payload->>'environmentid','') = ''
ORDER BY o.created_at, o.id LIMIT sqlc.arg(page_limit)::integer;

-- name: LockCumulativeEventLossRelease :one
SELECT release_config FROM deployment_event_subscription_intents
WHERE deployment_id = $1 AND status = 'staged'
  AND release_config->'event_loss_policy'->>'mode' = 'cumulative'
FOR UPDATE;

-- name: LockCanaryEventLossAcceptances :exec
SELECT pg_advisory_xact_lock(hashtextextended('canary-event-loss:' || sqlc.arg(account_id)::uuid::text, 0));

-- name: StartCanaryEventLossObservation :exec
INSERT INTO canary_event_loss_observations (deployment_id, account_id, app_id, active_matchers, progress)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (deployment_id) DO NOTHING;

-- name: LockCanaryEventLossObservation :one
SELECT o.active_matchers, o.progress, o.stale_reason, i.release_config, o.account_id
FROM canary_event_loss_observations o
JOIN deployment_event_subscription_intents i ON i.deployment_id = o.deployment_id
WHERE o.deployment_id = $1
FOR NO KEY UPDATE OF o;

-- name: ReadCanaryEventLossObservation :one
SELECT o.progress, o.stale_reason,
       EXISTS (SELECT 1 FROM canary_event_loss_pending p WHERE p.deployment_id = o.deployment_id) AS pending
FROM canary_event_loss_observations o WHERE o.deployment_id = $1;

-- name: CanaryEventLossPendingReceipts :many
SELECT p.outbox_id, o.created_at, o.payload
FROM canary_event_loss_pending p
LEFT JOIN event_fanout_outbox o ON o.id = p.outbox_id
WHERE p.deployment_id = sqlc.arg(deployment_id)
ORDER BY p.outbox_id LIMIT sqlc.arg(page_limit)::integer;

-- name: DeleteCanaryEventLossSampledReceipts :exec
DELETE FROM canary_event_loss_pending
WHERE deployment_id = sqlc.arg(deployment_id) AND outbox_id = ANY(sqlc.arg(outbox_ids)::bigint[]);

-- name: SaveCanaryEventLossObservation :exec
UPDATE canary_event_loss_observations SET progress = $2, stale_reason = $3 WHERE deployment_id = $1;
