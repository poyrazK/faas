-- name: TrackReleaseEventExecutionRoot :exec
WITH watching AS MATERIALIZED (
    SELECT w.id, w.opened_at, x.deadline_at
    FROM release_event_windows w
    JOIN release_event_execution_watches x ON x.window_id = w.id
    WHERE w.app_id = sqlc.arg(app_id)::uuid AND w.closed_at IS NULL AND x.finished_at IS NULL
    FOR SHARE OF x
)
UPDATE event_execution_roots AS r
SET release_event_watch_id = w.id
FROM watching w
WHERE r.root_invocation_id = sqlc.arg(invocation_id)::uuid
  AND r.outbox_id = sqlc.arg(outbox_id)::bigint
  AND r.account_id = sqlc.arg(account_id)::uuid AND r.app_id = sqlc.arg(app_id)::uuid
  AND r.release_event_watch_id IS NULL
  AND r.accepted_at >= w.opened_at AND r.accepted_at < w.deadline_at
  AND EXISTS (
      SELECT 1 FROM event_fanout_outbox o
      WHERE o.id = r.outbox_id AND o.account_id = r.account_id AND o.created_at = r.accepted_at
        AND coalesce(o.payload->>'environmentid', '') = ''
  )
  AND NOT EXISTS (
      SELECT 1 FROM event_fanout_attempt_history h WHERE h.outbox_id = r.outbox_id
        AND h.subscription_id = r.subscription_id::text AND h.action = 'operator_replay'
  );

-- name: RecordReleaseEventExecutionAnswer :exec
UPDATE invocation_attempt_history h
SET answered_by_deployment_id = sqlc.arg(deployment_id)::uuid
FROM event_execution_roots r, invocations i, deployments d
WHERE h.invocation_id = sqlc.arg(invocation_id)::uuid
  AND h.attempt = sqlc.arg(attempt)::integer AND h.replay_generation = 0
  AND h.account_id = sqlc.arg(account_id)::uuid AND h.app_id = sqlc.arg(app_id)::uuid
  AND h.answered_by_deployment_id IS NULL
  AND r.release_event_watch_id IS NOT NULL AND r.root_invocation_id = h.invocation_id
  AND r.root_created_at = h.root_created_at AND r.account_id = h.account_id AND r.app_id = h.app_id
  AND i.id = h.invocation_id AND i.created_at = r.root_created_at AND i.app_id = h.app_id AND i.account_id = h.account_id
  AND i.source = 'async_invoke' AND i.replay_generation = 0
  AND d.id = sqlc.arg(deployment_id)::uuid AND d.app_id = h.app_id;

-- name: ReadReleaseEventExecutionWatch :one
SELECT x.progress, x.deadline_at, x.min_events, x.max_failed_events, x.max_terminal_failed_events,
       x.rollback_due_at, x.rollback_blocked_at, x.rollback_blocked_code, w.opened_at, w.previous_deployment_id,
       op.id AS rollback_operation_id, op.receipt AS rollback_receipt
FROM release_event_execution_watches x JOIN release_event_windows w ON w.id = x.window_id
LEFT JOIN deployment_rollback_operations op ON op.id = x.window_id AND x.rollback_due_at IS NOT NULL
WHERE w.deployment_id = sqlc.arg(deployment_id)::uuid
ORDER BY w.opened_at DESC LIMIT 1;

-- name: DueReleaseEventExecutionWatches :many
SELECT x.window_id FROM release_event_execution_watches x
JOIN release_event_windows w ON w.id = x.window_id JOIN apps a ON a.id = w.app_id
WHERE x.finished_at IS NULL AND x.next_check_at <= clock_timestamp() AND a.status <> 'deleted'
ORDER BY x.next_check_at, x.window_id LIMIT sqlc.arg(page_limit)::integer;

-- name: LockReleaseEventExecutionWatch :one
SELECT x.progress, x.deadline_at, x.min_events, x.max_failed_events, x.max_terminal_failed_events,
       w.app_id, a.account_id, w.deployment_id, w.previous_deployment_id,
       w.opened_at, clock_timestamp()::timestamptz AS checked_at, least(x.deadline_at, w.closed_at)::timestamptz AS window_end,
       w.closed_at, x.finished_at
FROM release_event_execution_watches x
JOIN release_event_windows w ON w.id = x.window_id
JOIN apps a ON a.id = w.app_id
WHERE x.window_id = sqlc.arg(window_id)::uuid AND x.finished_at IS NULL AND a.status <> 'deleted'
FOR UPDATE OF x SKIP LOCKED;

-- name: ReleaseEventExecutionWatchAttempts :many
WITH roots AS MATERIALIZED (
    SELECT r.root_invocation_id, r.root_created_at, r.outbox_id, r.accepted_at
    FROM event_execution_roots r
    WHERE r.release_event_watch_id = sqlc.arg(window_id)::uuid
      AND r.account_id = sqlc.arg(account_id)::uuid AND r.app_id = sqlc.arg(app_id)::uuid
      AND r.accepted_at < sqlc.arg(window_end)::timestamptz
    ORDER BY r.accepted_at, r.root_invocation_id LIMIT sqlc.arg(root_limit)::integer
)
SELECT r.outbox_id, r.root_invocation_id, r.accepted_at,
       coalesce(o.source, '')::text AS event_source, coalesce(o.event_id, '')::text AS event_id,
       coalesce(h.attempt, 0)::integer AS attempt,
       CASE WHEN h.finished_at >= sqlc.arg(window_end)::timestamptz THEN 'running'
            -- The gateway records the answer just after the attempt; a recent
            -- attempt without one is still settling, not unknown.
            WHEN h.finished_at > sqlc.arg(answer_grace_since)::timestamptz AND h.answered_by_deployment_id IS NULL THEN 'running'
            ELSE coalesce(h.outcome, '') END::text AS outcome,
       CASE WHEN h.finished_at < sqlc.arg(window_end)::timestamptz THEN h.answered_by_deployment_id
            END::uuid AS answered_by_deployment_id,
       CASE WHEN i.created_at >= sqlc.arg(window_end)::timestamptz OR i.received_at >= sqlc.arg(window_end)::timestamptz
            THEN 'pending' ELSE coalesce(i.state, '') END::text AS invocation_state
FROM roots r
LEFT JOIN invocation_attempt_history h ON h.invocation_id = r.root_invocation_id
    AND h.root_created_at = r.root_created_at AND h.root_invocation_id = r.root_invocation_id
    AND h.replay_generation = 0 AND h.started_at < sqlc.arg(window_end)::timestamptz
LEFT JOIN invocations i ON i.id = r.root_invocation_id AND i.created_at = r.root_created_at AND i.replay_generation = 0
LEFT JOIN event_fanout_outbox o ON o.id = r.outbox_id AND o.account_id = sqlc.arg(account_id)::uuid AND o.created_at = r.accepted_at
ORDER BY r.accepted_at, r.root_invocation_id, h.attempt LIMIT sqlc.arg(attempt_limit)::integer;

-- name: SaveReleaseEventExecutionWatch :exec
UPDATE release_event_execution_watches
SET progress = sqlc.arg(progress)::jsonb, next_check_at = sqlc.arg(next_check_at)::timestamptz,
    finished_at = sqlc.narg(finished_at)::timestamptz,
    rollback_due_at = coalesce(rollback_due_at, sqlc.narg(rollback_due_at)::timestamptz)
WHERE window_id = sqlc.arg(window_id)::uuid;

-- name: LockReleaseEventExecutionRollback :one
SELECT x.rollback_due_at, x.rollback_blocked_code, x.max_terminal_failed_events,
       x.min_events, x.finished_at, x.deadline_at, w.opened_at, w.closed_at, w.previous_deployment_id,
       w.deployment_id, w.app_id, a.account_id
FROM release_event_execution_watches x JOIN release_event_windows w ON w.id = x.window_id
JOIN apps a ON a.id = w.app_id
WHERE x.window_id = sqlc.arg(window_id)::uuid AND w.app_id = sqlc.arg(app_id)::uuid
  AND x.max_terminal_failed_events IS NOT NULL
FOR UPDATE OF x;

-- name: BlockReleaseEventExecutionRollback :exec
UPDATE release_event_execution_watches x
SET rollback_blocked_at = clock_timestamp(), rollback_blocked_code = sqlc.arg(code)::text
WHERE x.window_id = sqlc.arg(window_id)::uuid AND x.rollback_due_at IS NOT NULL
  AND x.rollback_blocked_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM deployment_rollback_operations op WHERE op.id = x.window_id);
