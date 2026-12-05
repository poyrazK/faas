-- name: ReadReleaseEventRoutingHandlerFollowupWindow :one
SELECT id FROM release_event_windows WHERE app_id=$1 AND closed_at IS NULL;

-- name: ClaimReleaseEventRoutingHandlerRetryProtectionWarning :one
SELECT s.id AS selection_id,s.batch_id,s.account_id,s.target_deployment_id,s.receipt_protection_until,
       n.publisher_org_id,b.incident_id,w.app_id,w.deployment_id
FROM release_event_routing_handler_retry_selections s
JOIN release_event_routing_handler_retry_selection_notices n ON n.selection_id=s.id
JOIN release_event_routing_retry_batches b ON b.id=s.batch_id
JOIN release_event_routing_incidents incident ON incident.id=b.incident_id
JOIN release_event_windows w ON w.id=incident.window_id
WHERE s.protection_warning_processed_at IS NULL AND s.receipt_protection_until>sqlc.arg(now_at)::timestamptz
    AND s.receipt_protection_until<=sqlc.arg(warning_until)::timestamptz
ORDER BY s.receipt_protection_until,s.id LIMIT 1 FOR NO KEY UPDATE OF s SKIP LOCKED;

-- name: CountReleaseEventRoutingHandlerRetryProtectedItems :one
WITH protected AS MATERIALIZED (
    SELECT i.position FROM release_event_routing_handler_retry_selection_items i
    JOIN event_fanout_outbox o ON o.id=i.protected_outbox_id AND o.created_at=i.accepted_at
        AND o.account_id=sqlc.arg(account_id)::uuid
    WHERE i.selection_id=sqlc.arg(selection_id)::uuid AND i.state IN ('pending','waiting')
    ORDER BY i.position FOR SHARE OF i
)
SELECT count(*)::integer FROM protected;

-- name: MarkReleaseEventRoutingHandlerRetryProtectionWarningProcessed :exec
UPDATE release_event_routing_handler_retry_selections
SET protection_warning_processed_at=clock_timestamp() WHERE id=$1;

-- name: ReadReleaseEventRoutingHandlerFollowupSource :one
SELECT i.* FROM invocations i
WHERE i.id=sqlc.arg(id)::uuid AND i.account_id=sqlc.arg(account_id)::uuid
    AND i.environment_id IS NULL AND NOT EXISTS (SELECT 1 FROM customer_operation_executions e WHERE e.invocation_id=i.id);

-- name: SetReleaseEventRoutingHandlerFollowupTarget :exec
UPDATE release_event_routing_handler_retry_selections
SET target_deployment_id=sqlc.arg(target_deployment_id)::uuid,
    receipt_protection_until=sqlc.narg(receipt_protection_until)::timestamptz
WHERE id=sqlc.arg(selection_id)::uuid;

-- name: ReadReleaseEventRoutingHandlerFollowupReceipts :many
SELECT d.position,d.accepted_at,d.routing_generation,d.outbox_id
FROM release_event_routing_retry_batches b
JOIN release_event_routing_retry_batch_deliveries d ON d.batch_id=b.id
JOIN release_event_routing_recoveries recovery ON recovery.job_id=d.job_id AND recovery.incident_id=b.incident_id
JOIN event_replay_jobs job ON job.id=d.job_id AND job.account_id=sqlc.arg(account_id)::uuid AND job.app_id=sqlc.arg(subscriber_id)::uuid
JOIN event_fanout_outbox o ON o.id=d.outbox_id AND o.account_id=job.account_id AND o.created_at=d.accepted_at
JOIN event_fanout_recipients r ON r.outbox_id=o.id AND r.backfill_job_id=job.id AND r.app_id=job.app_id
    AND r.subscription_id=job.subscription_id::text AND r.generation=d.routing_generation AND r.state='enqueued'
WHERE b.id=sqlc.arg(batch_id)::uuid AND b.incident_id=sqlc.arg(incident_id)::uuid
    AND d.routing_state='enqueued' AND d.terminal_state IN ('failed','dead_lettered');

-- name: LinkReleaseEventRoutingHandlerFollowupReplay :execrows
WITH child AS MATERIALIZED (
    SELECT inv.id,inv.created_at,inv.replay_generation FROM invocations inv
    WHERE inv.id=sqlc.arg(invocation_id)::uuid AND inv.created_at=sqlc.arg(invocation_created_at)::timestamptz
        AND inv.replay_generation=sqlc.arg(replay_generation)::bigint
    FOR SHARE OF inv
)
INSERT INTO release_event_routing_handler_followup_replays(selection_id,position,invocation_id,invocation_created_at,replay_generation)
SELECT sqlc.arg(selection_id)::uuid,sqlc.arg(position)::integer,id,created_at,replay_generation FROM child;

-- name: CaptureReleaseEventRoutingHandlerFollowupReplay :exec
SELECT capture_release_event_routing_handler_followup_execution(inv) FROM invocations inv
WHERE inv.id=sqlc.arg(invocation_id)::uuid AND inv.created_at=sqlc.arg(invocation_created_at)::timestamptz;

-- name: ReadReleaseEventRoutingHandlerRetryRecoveries :many
WITH RECURSIVE lineage AS (
    SELECT (root->>'selection_id')::uuid AS root_selection_id,(root->>'batch_id')::uuid AS batch_id,
           (root->>'position')::integer AS position,(root->>'accepted_at')::timestamptz AS accepted_at,
           (root->>'routing_generation')::bigint AS routing_generation,(root->>'replay_id')::uuid AS replay_id,
           (root->>'replay_created_at')::timestamptz AS replay_created_at,(root->>'replay_generation')::bigint AS replay_generation,
           NULL::uuid AS followup_selection_id,NULL::timestamptz AS followup_created_at,0::integer AS recovery_priority
    FROM jsonb_array_elements(sqlc.arg(roots)::jsonb) root
    UNION
    SELECT parent.root_selection_id,parent.batch_id,parent.position,parent.accepted_at,parent.routing_generation,
           replay.invocation_id,replay.invocation_created_at,replay.replay_generation,s.id,s.created_at,
           CASE WHEN replay.terminal_state='succeeded' AND replay.recorded_at IS NOT NULL THEN 2
                WHEN i.state IN ('pending','waiting') OR live.state IN ('pending','dispatching') THEN 1
                ELSE 0 END
    FROM lineage parent
    JOIN release_event_routing_handler_retry_selection_items i ON i.position=parent.position
        AND i.accepted_at=parent.accepted_at AND i.routing_generation=parent.routing_generation
        AND i.invocation_id=parent.replay_id AND i.invocation_created_at=parent.replay_created_at
        AND i.replay_generation=parent.replay_generation AND i.followup_due_at IS NOT NULL
    JOIN release_event_routing_handler_retry_selections s ON s.id=i.selection_id AND s.batch_id=parent.batch_id
        AND s.account_id=sqlc.arg(account_id)::uuid AND s.parent_selection_id IS NOT NULL
    LEFT JOIN release_event_routing_handler_followup_replays replay ON replay.selection_id=i.selection_id
        AND replay.position=i.position AND replay.invocation_id=i.replay_invocation_id
        AND i.state IN ('queued','already_linked')
    LEFT JOIN invocations live ON live.id=replay.invocation_id AND live.created_at=replay.invocation_created_at
        AND live.replay_generation=replay.replay_generation AND replay.terminal_state IS NULL
)
SELECT DISTINCT ON (root_selection_id,position)
       root_selection_id,position,followup_selection_id,replay_id AS followup_replay_id,
       (CASE recovery_priority WHEN 2 THEN 'recovered' WHEN 1 THEN 'pending' ELSE 'needs_attention' END)::text AS status
FROM lineage
WHERE followup_selection_id IS NOT NULL
ORDER BY root_selection_id,position,recovery_priority DESC,followup_created_at DESC,followup_selection_id DESC;
