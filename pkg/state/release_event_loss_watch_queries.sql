-- name: ReleaseEventLossWatchDue :many
SELECT w.window_id FROM release_event_loss_watches w
JOIN release_event_windows r ON r.id = w.window_id JOIN apps a ON a.id = r.app_id
WHERE w.finished_at IS NULL AND w.next_check_at <= clock_timestamp() AND a.status <> 'deleted'
ORDER BY w.next_check_at, w.window_id LIMIT sqlc.arg(page_limit)::integer;

-- name: LockReleaseEventLossWatchOwners :one
-- The age check and webhook enqueue use the same transaction as sampling.
-- Acquire the outbox's FK owners before the watch row and acceptance fence.
WITH owner AS MATERIALIZED (
    SELECT a.account_id, a.id AS app_id
    FROM release_event_windows r JOIN apps a ON a.id = r.app_id
    WHERE r.id = sqlc.arg(window_id)::uuid AND a.status <> 'deleted'
), locked_account AS MATERIALIZED (
    SELECT ac.id FROM accounts ac JOIN owner o ON o.account_id = ac.id
    FOR KEY SHARE OF ac
)
SELECT a.id FROM locked_account ac JOIN owner o ON o.account_id = ac.id
JOIN apps a ON a.id = o.app_id AND a.account_id = ac.id AND a.status <> 'deleted'
FOR KEY SHARE OF a;

-- name: LockReleaseEventLossWatch :one
SELECT w.*, a.account_id, r.app_id, r.deployment_id, r.opened_at, r.previous_deployment_id
FROM release_event_loss_watches w
JOIN release_event_windows r ON r.id = w.window_id JOIN apps a ON a.id = r.app_id
WHERE w.window_id = sqlc.arg(window_id)::uuid AND w.finished_at IS NULL AND w.next_check_at <= clock_timestamp()
FOR UPDATE OF w SKIP LOCKED;

-- name: ReleaseEventLossWatchBoundary :one
SELECT clock_timestamp()::timestamptz AS checked_at, r.closed_at, d.serving_ended_at,
       (a.status <> 'deleted' AND EXISTS (
           SELECT 1 FROM production_event_releases(r.app_id) p WHERE p.deployment_id = r.deployment_id
       )) AS serving
FROM release_event_windows r JOIN deployments d ON d.id = r.deployment_id JOIN apps a ON a.id = r.app_id
WHERE r.id = sqlc.arg(window_id)::uuid;

-- name: ReleaseEventLossWatchReceipts :many
SELECT o.id, o.created_at, o.source, o.event_id, o.event_type, o.payload, o.recipient_snapshot
FROM event_fanout_outbox o
WHERE o.account_id = sqlc.arg(account_id)::uuid
  AND (o.created_at, o.id) > (sqlc.arg(after_at)::timestamptz, sqlc.arg(after_id)::bigint)
  AND o.created_at < sqlc.arg(until_at)::timestamptz
  AND coalesce(o.payload->>'environmentid', '') = ''
  AND event_app_in_producer_reach(o.account_id, o.payload->>'producer', sqlc.arg(app_id)::text)
ORDER BY o.created_at, o.id LIMIT sqlc.arg(page_limit)::integer;

-- name: SaveReleaseEventLossWatch :exec
UPDATE release_event_loss_watches
SET progress = sqlc.arg(progress)::jsonb, cursor_at = sqlc.arg(cursor_at)::timestamptz,
    cursor_id = sqlc.arg(cursor_id)::bigint, next_check_at = sqlc.arg(next_check_at)::timestamptz,
    finished_at = sqlc.narg(finished_at)::timestamptz,
    rollback_due_at = coalesce(rollback_due_at, sqlc.narg(rollback_due_at)::timestamptz),
    rollback_blocked_at = coalesce(rollback_blocked_at, sqlc.narg(rollback_blocked_at)::timestamptz),
    rollback_blocked_code = CASE WHEN rollback_blocked_at IS NULL THEN sqlc.arg(rollback_blocked_code)::text ELSE rollback_blocked_code END
WHERE window_id = sqlc.arg(window_id)::uuid;

-- name: ReadReleaseEventLossWatch :one
SELECT w.progress, w.deadline_at, w.min_events, w.max_event_loss, w.finished_at,
       w.rollback_enabled, w.rollback_due_at, coalesce(w.rollback_operation_id, op.id)::uuid AS rollback_operation_id, w.rollback_blocked_at, w.rollback_blocked_code,
       r.app_id, r.deployment_id, r.opened_at, r.closed_at, r.previous_deployment_id, a.account_id,
       op.receipt AS rollback_receipt
FROM release_event_loss_watches w
JOIN release_event_windows r ON r.id = w.window_id JOIN apps a ON a.id = r.app_id
LEFT JOIN deployment_rollback_operations op ON op.id = w.window_id AND w.rollback_due_at IS NOT NULL
WHERE r.deployment_id = sqlc.arg(deployment_id)::uuid
ORDER BY r.opened_at DESC LIMIT 1;

-- name: DueReleaseEventWatchRollbacks :many
WITH due AS (
    SELECT window_id, rollback_due_at, deadline_at, 'event_loss_watch'::text AS trigger
    FROM release_event_loss_watches
    WHERE rollback_due_at IS NOT NULL AND rollback_operation_id IS NULL AND rollback_blocked_at IS NULL
    UNION ALL
    SELECT window_id, rollback_due_at, deadline_at, 'event_execution_watch'::text AS trigger
    FROM release_event_execution_watches
    WHERE rollback_due_at IS NOT NULL AND rollback_blocked_at IS NULL
)
SELECT due.window_id, r.app_id, a.account_id, r.deployment_id, r.previous_deployment_id, due.trigger,
       (due.deadline_at <= clock_timestamp())::bool AS expired
FROM due JOIN release_event_windows r ON r.id = due.window_id
JOIN apps a ON a.id = r.app_id
WHERE a.status <> 'deleted'
  AND NOT EXISTS (SELECT 1 FROM deployment_rollback_operations op WHERE op.id = due.window_id)
ORDER BY due.rollback_due_at, due.window_id, due.trigger LIMIT sqlc.arg(page_limit)::integer;

-- name: LockReleaseEventLossRollback :one
SELECT w.rollback_due_at, w.rollback_operation_id, w.rollback_blocked_code,
       w.finished_at, w.deadline_at, w.cursor_at, w.cursor_id, w.progress,
       r.deployment_id, r.previous_deployment_id
FROM release_event_loss_watches w JOIN release_event_windows r ON r.id = w.window_id
WHERE w.window_id = sqlc.arg(window_id)::uuid AND r.app_id = sqlc.arg(app_id)::uuid
  AND w.rollback_enabled
FOR UPDATE OF w;

-- name: ReleaseEventLossRollbackServing :one
-- The production lane takes precedence over the default lane. Rollback must
-- still belong to the open subscription window and its exact full release.
SELECT d.scope, (
    r.id IS NOT NULL AND r.previous_deployment_id = sqlc.arg(target_id)::uuid AND r.closed_at IS NULL
    AND d.id = full_production_event_release(d.app_id) AND d.traffic_percent = 100
    AND d.scope IN ('', 'default', 'production') AND d.rollout_state NOT IN ('pending','rolling_out')
    AND NOT EXISTS (
        SELECT 1 FROM deployments other
        WHERE other.app_id = d.app_id AND other.id <> d.id AND other.status = 'live'
          AND other.deleted_at IS NULL AND other.traffic_percent > 0
          AND (other.scope = d.scope OR (d.scope IN ('', 'default') AND other.scope = 'production'))
    )
)::bool AS serving
FROM deployments d LEFT JOIN release_event_windows r
  ON r.id = sqlc.arg(window_id)::uuid AND r.deployment_id = d.id AND r.app_id = d.app_id
WHERE d.id = sqlc.arg(current_id)::uuid;

-- name: AttachReleaseEventLossRollback :exec
UPDATE release_event_loss_watches SET rollback_operation_id = window_id
WHERE window_id = sqlc.arg(window_id)::uuid;

-- name: BlockReleaseEventLossRollback :exec
UPDATE release_event_loss_watches SET rollback_blocked_at = clock_timestamp(), rollback_blocked_code = sqlc.arg(code)::text
WHERE window_id = sqlc.arg(window_id)::uuid AND rollback_enabled AND rollback_due_at IS NOT NULL
  AND rollback_operation_id IS NULL AND rollback_blocked_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM deployment_rollback_operations op WHERE op.id = release_event_loss_watches.window_id);

-- name: HasPendingReleaseCommandForEventLossRollback :one
SELECT EXISTS (
    SELECT 1 FROM app_tasks t
    WHERE t.app_id = sqlc.arg(app_id)::uuid AND t.kind = 'release'
      AND coalesce(nullif(t.deployment_scope,''), 'default') = sqlc.arg(scope)::text
      AND t.status IN ('queued','restoring','running')
)::bool AS pending;
