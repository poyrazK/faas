-- ADR-20261020085706: release approvals.

-- name: UpsertAppReleaseApprovalPolicy :one
INSERT INTO app_release_approval_policies (
  app_id, account_id, required_approvals, after_stage, timeout_minutes, approvers,
  allow_self_approval, notify_channel_ids, updated_by, created_at, updated_at, require_passing_sandbox_suite
)
VALUES (
  sqlc.arg(app_id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(required_approvals)::smallint,
  sqlc.arg(after_stage)::smallint, sqlc.arg(timeout_minutes)::integer, sqlc.arg(approvers)::text,
  sqlc.arg(allow_self_approval)::boolean, sqlc.arg(notify_channel_ids)::uuid[], sqlc.arg(updated_by)::text,
  sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz,
  coalesce(sqlc.narg(require_passing_sandbox_suite)::boolean, false)
)
ON CONFLICT (app_id) DO UPDATE SET
  required_approvals = EXCLUDED.required_approvals,
  after_stage = EXCLUDED.after_stage,
  timeout_minutes = EXCLUDED.timeout_minutes,
  approvers = EXCLUDED.approvers,
  allow_self_approval = EXCLUDED.allow_self_approval,
  notify_channel_ids = EXCLUDED.notify_channel_ids,
  updated_by = EXCLUDED.updated_by,
  require_passing_sandbox_suite = coalesce(sqlc.narg(require_passing_sandbox_suite)::boolean, app_release_approval_policies.require_passing_sandbox_suite),
  updated_at = EXCLUDED.updated_at
RETURNING *;

-- name: GetAppReleaseApprovalPolicy :one
SELECT * FROM app_release_approval_policies WHERE app_id = sqlc.arg(app_id)::uuid;

-- name: DeleteAppReleaseApprovalPolicy :one
DELETE FROM app_release_approval_policies WHERE app_id = sqlc.arg(app_id)::uuid
RETURNING *;

-- name: CreateDeploymentReleaseApproval :one
-- Records one person's decision on a release; a second decision by the same
-- person returns no row.
INSERT INTO deployment_release_approvals (
  id, account_id, app_id, deployment_id, approver_account_id, approver, approver_role,
  decision, comment, created_at
)
VALUES (
  sqlc.arg(id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(app_id)::uuid,
  sqlc.arg(deployment_id)::uuid, sqlc.arg(approver_account_id)::uuid, sqlc.arg(approver)::text,
  sqlc.arg(approver_role)::text, sqlc.arg(decision)::text, sqlc.arg(comment)::text,
  sqlc.arg(now)::timestamptz
)
ON CONFLICT (deployment_id, approver_account_id) DO NOTHING
RETURNING *;

-- name: ListDeploymentReleaseApprovals :many
SELECT * FROM deployment_release_approvals
 WHERE deployment_id = sqlc.arg(deployment_id)::uuid
 ORDER BY created_at, id;

-- name: EnqueueReleaseApprovalEvent :one
-- Records an event once per release and kind; a repeat returns no row.
INSERT INTO release_approval_events (
  id, account_id, app_id, deployment_id, event, channel_ids, payload, next_attempt_at, created_at
)
VALUES (
  sqlc.arg(id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(app_id)::uuid, sqlc.arg(deployment_id)::uuid,
  sqlc.arg(event)::text, sqlc.arg(channel_ids)::uuid[], sqlc.arg(payload)::jsonb, sqlc.arg(now)::timestamptz,
  sqlc.arg(now)::timestamptz
)
ON CONFLICT (deployment_id, event) DO NOTHING
RETURNING id;

-- name: ListDueReleaseApprovalEvents :many
SELECT * FROM release_approval_events
 WHERE state IN ('pending', 'cache_pending') AND next_attempt_at <= sqlc.arg(now)::timestamptz
 ORDER BY next_attempt_at, id
 LIMIT sqlc.arg(max_events)::integer;

-- name: ClaimCacheRefreshFailureNotice :one
-- Move the due time forward before sending so concurrent ticks cannot both
-- send. A stale release or removed destination cancels the notice.
WITH current AS (
    SELECT e.id, EXISTS (
        SELECT 1 FROM response_cache_publications p
        JOIN response_cache_deploy_targets t ON t.app_id = p.app_id AND t.deployment_id = p.target_deployment_id
            AND t.updated_at = p.deploy_plan_updated_at
            AND (p.rollback_operation_id IS NULL OR t.activated_at = p.cutover_at)
        JOIN response_cache_deploy_plans plan ON plan.app_id = t.app_id
        JOIN notification_channels c ON c.id = e.channel_ids[1] AND c.account_id = e.account_id
        WHERE e.event LIKE 'cache_refresh_failed:%'
          AND p.id = split_part(e.event, ':', 2)::uuid AND c.id = ANY(plan.notification_channel_ids) AND c.kind IN ('email', 'slack')
        UNION ALL
        SELECT 1 FROM canary_cache_preparations prep
        JOIN deployments d ON d.id = prep.deployment_id AND d.app_id = prep.app_id
        JOIN response_cache_deploy_plans plan ON plan.app_id = prep.app_id AND plan.updated_at = prep.plan_updated_at
        JOIN notification_channels c ON c.id = e.channel_ids[1] AND c.account_id = e.account_id
        WHERE e.event LIKE 'canary_cache_held:%' AND prep.deployment_id = e.deployment_id AND prep.app_id = e.app_id
          AND d.canary_step = prep.step AND d.status = 'live' AND d.deleted_at IS NULL AND d.traffic_percent BETWEEN 1 AND 99
          AND d.rollout_state IN ('pending', 'rolling_out') AND prep.state = 'failed' AND prep.policy = 'hold'
          AND prep.recovery_action <> 'regular_refresh' AND c.id = ANY(plan.notification_channel_ids) AND c.kind IN ('email', 'slack')
    ) AS should_send
    FROM release_approval_events e WHERE e.id = sqlc.arg(id)::uuid AND e.state = 'cache_pending'
)
UPDATE release_approval_events e
SET next_attempt_at = now() + interval '2 minutes',
    state = CASE WHEN current.should_send THEN 'cache_pending' ELSE 'failed' END,
    last_error = CASE WHEN current.should_send THEN e.last_error ELSE 'The production target or notification channel changed' END
FROM current
WHERE e.id = current.id AND e.state = 'cache_pending' AND e.next_attempt_at <= now()
RETURNING (e.state = 'cache_pending')::boolean AS claimed;

-- name: FinishReleaseApprovalEvent :execrows
-- Records one delivery attempt of a pending event.
UPDATE release_approval_events
   SET state = CASE WHEN release_approval_events.state = 'cache_pending' AND sqlc.arg(state)::text = 'pending'
           THEN 'cache_pending' ELSE sqlc.arg(state)::text END,
       attempts = attempts + 1,
       last_error = sqlc.arg(last_error)::text,
       next_attempt_at = sqlc.arg(next_attempt_at)::timestamptz,
       delivered_at = sqlc.narg(delivered_at)::timestamptz
 WHERE id = sqlc.arg(id)::uuid AND state IN ('pending', 'cache_pending');

-- name: ListReleaseApprovalPoliciesOnlyNotifyingChannel :many
-- Approval policies whose only remaining approvals-capable channel is this
-- one: deleting it would leave releases waiting for approval unannounced
-- (ADR-20261020085706 amendment 7).
SELECT a.slug FROM app_release_approval_policies p
JOIN apps a ON a.id = p.app_id
WHERE sqlc.arg(channel_id)::uuid = ANY(p.notify_channel_ids)
  AND NOT EXISTS (
        SELECT 1 FROM notification_channels c
         WHERE c.id = ANY(p.notify_channel_ids) AND c.id <> sqlc.arg(channel_id)::uuid AND c.kind <> 'pagerduty')
ORDER BY a.slug LIMIT sqlc.arg(max_rows)::integer;

-- name: ListScheduledReleasesOnlyNotifyingChannel :many
-- Pending schedules whose only remaining approvals-capable channel is this
-- one: deleting it would start or block them unannounced.
SELECT a.slug, d.revision FROM scheduled_releases s
JOIN apps a ON a.id = s.app_id
JOIN deployments d ON d.id = s.deployment_id
WHERE s.state = 'scheduled' AND sqlc.arg(channel_id)::uuid = ANY(s.notify_channel_ids)
  AND NOT EXISTS (
        SELECT 1 FROM notification_channels c
         WHERE c.id = ANY(s.notify_channel_ids) AND c.id <> sqlc.arg(channel_id)::uuid AND c.kind <> 'pagerduty')
ORDER BY s.release_at, s.id LIMIT sqlc.arg(max_rows)::integer;
