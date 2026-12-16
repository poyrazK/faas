-- name: ListRuntimeFailureEventsAfter :many
-- ADR-20261215205834: the runtime failures that may open Issues, in commit
-- order after the projector's (at, id) cursor. Only the typed rows schedd
-- emits through pkg/events carry app_id; its untyped audit twins (app,
-- deployment) are left out so one failure is read once. A failed boot is
-- read only when the VM failed to start and it was not a mirror-mode
-- candidate boot, as the boot_failures metric counts it. events_kind_at_idx
-- serves each kind's range.
SELECT id, at, kind, data
  FROM events
 WHERE kind IN ('instances.workload_oom_failed', 'wake.boot_failed', 'instances.liveness_failed', 'instances.parked_liveness_exhausted')
   AND data ? 'app_id'
   AND (kind <> 'wake.boot_failed' OR (data->>'reason' = 'vmm_boot_failed' AND NOT (data ? 'mirror')))
   AND (at, id) > (sqlc.arg(after_at)::timestamptz, sqlc.arg(after_id)::bigint)
   AND at < sqlc.arg(until)::timestamptz
 ORDER BY at, id
 LIMIT sqlc.arg(row_limit)::integer;

-- name: RuntimeFailureNodeServedOtherDeployment :one
-- ADR-20261215205834 (the ADR-605 amendment 2 rule): a failed boot or a
-- liveness failure is the app's own only when the same node completed a boot
-- of another deployment in the window, so a node fault never reads as the
-- app failing. A boot failure names its node; a liveness failure names its
-- instance, whose row keeps the node after it stops. The window is 20
-- minutes, which bounds the events_kind_at_idx scan.
SELECT EXISTS (
  SELECT 1
    FROM events c
   WHERE c.kind = 'wake.boot_completed'
     AND c.at >= sqlc.arg(window_start)::timestamptz
     AND c.at <= sqlc.arg(window_end)::timestamptz
     AND c.data->>'node_id' = coalesce(
           nullif(sqlc.arg(node_id)::text, ''),
           (SELECT i.node_id::text FROM instances i WHERE i.id = sqlc.narg(instance_id)::uuid))
     AND c.data->>'deployment_id' IS DISTINCT FROM sqlc.arg(deployment_id)::text
)::boolean AS served;

-- name: ListDeploymentLivenessFailures :many
-- The liveness failures behind a restart-loop park (ADR-20261215205834): the
-- deployment's failures in the park's window, oldest first.
SELECT id, at, data
  FROM events
 WHERE kind = 'instances.liveness_failed'
   AND at >= sqlc.arg(since)::timestamptz
   AND at <= sqlc.arg(until)::timestamptz
   AND data->>'deployment_id' = sqlc.arg(deployment_id)::text
 ORDER BY at, id
 LIMIT sqlc.arg(row_limit)::integer;

-- name: EnqueueIssueRuntimeLogEvidence :execrows
-- ADR-20261215205834 slice 2: a recorded runtime occurrence waits for its
-- instance's archived log lines. Only an occurrence that was stored is
-- queued, and a retry or a second apid queues nothing more.
INSERT INTO issue_runtime_log_evidence (app_id, deployment_id, event_id, account_id, instance_id, failed_at, next_attempt_at)
SELECT e.app_id, e.deployment_id, e.event_id, sqlc.arg(account_id)::uuid, sqlc.arg(instance_id)::uuid,
       sqlc.arg(failed_at)::timestamptz, sqlc.arg(next_attempt_at)::timestamptz
  FROM issue_events e
 WHERE e.app_id = sqlc.arg(app_id)::uuid AND e.deployment_id = sqlc.arg(deployment_id)::uuid AND e.event_id = sqlc.arg(event_id)::uuid
ON CONFLICT (app_id, deployment_id, event_id) DO NOTHING;

-- name: ListDueIssueRuntimeLogEvidence :many
-- The pending evidence due for an archive read, soonest first.
SELECT app_id, deployment_id, event_id, account_id, instance_id, failed_at, attempts
  FROM issue_runtime_log_evidence
 WHERE status = 'pending' AND next_attempt_at <= sqlc.arg(now)::timestamptz
 ORDER BY next_attempt_at, event_id
 LIMIT sqlc.arg(row_limit)::integer;

-- name: SettleIssueRuntimeLogEvidence :execrows
-- Attach the lines, record that none were archived, or schedule another read.
UPDATE issue_runtime_log_evidence
   SET status = sqlc.arg(status)::text, lines = sqlc.arg(lines)::jsonb, attempts = attempts + 1,
       next_attempt_at = sqlc.arg(next_attempt_at)::timestamptz, updated_at = now()
 WHERE app_id = sqlc.arg(app_id)::uuid AND deployment_id = sqlc.arg(deployment_id)::uuid
   AND event_id = sqlc.arg(event_id)::uuid AND status = 'pending';

-- name: ListIssueRuntimeLogEvidence :many
-- The log evidence of the occurrences an issue detail page shows.
SELECT deployment_id, event_id, status, lines
  FROM issue_runtime_log_evidence
 WHERE app_id = sqlc.arg(app_id)::uuid AND event_id = ANY(sqlc.arg(event_ids)::uuid[]);
