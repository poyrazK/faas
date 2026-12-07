-- name: ReadReleaseReview :one
SELECT a.id::text AS app_id,
       encode(sha256(convert_to(((to_jsonb(a) - ARRAY[
           'last_scale_out_at', 'last_scale_in_at', 'node_id', 'reassigned_at',
           'parked_deployment_id', 'parked_deployment'
       ]) || CASE WHEN sqlc.arg(scope)::text = 'default' THEN '{}'::jsonb ELSE
       jsonb_build_object('environment',to_jsonb(e),'spec',to_jsonb(s),'route',to_jsonb(r)) END)::text, 'UTF8')), 'hex') AS configuration_hash,
	   sqlc.arg(scope)::text AS scope,
	   CASE WHEN sqlc.arg(scope)::text = 'default' THEN '' ELSE a.project_id::text END::text AS project_id,
	   coalesce(e.id::text,'')::text AS environment_id,
	   coalesce(s.revision,0)::bigint AS workload_revision,
	   coalesce(s.config_hash,'')::text AS workload_config_hash,
	   coalesce(e.protected,false)::boolean AS protected,
       coalesce((SELECT d.id::text FROM deployments d
                 WHERE d.app_id=a.id AND d.scope=sqlc.arg(scope)::text
                 ORDER BY d.created_at DESC, d.id DESC LIMIT 1), '')::text AS latest_deployment_id,
       ARRAY(SELECT d.id::text FROM deployments d
             WHERE d.app_id=a.id AND d.scope=sqlc.arg(scope)::text
               AND d.status='live' AND d.traffic_percent>0 ORDER BY d.id)::text[] AS serving_deployment_ids
FROM apps a
LEFT JOIN project_environments e ON e.project_id=a.project_id AND e.account_id=a.account_id AND e.slug=sqlc.arg(scope)::text
LEFT JOIN project_environment_workload_heads h ON h.environment_id=e.id AND h.app_id=a.id
LEFT JOIN project_environment_workload_specs s ON s.id=h.spec_id
LEFT JOIN project_environment_route_policies r ON r.app_id=a.id AND r.environment_slug=e.slug
WHERE a.id=sqlc.arg(app_id)::uuid AND a.status <> 'deleted'
  AND (sqlc.arg(scope)::text='default' OR e.id IS NOT NULL);

-- name: LockReviewedEnvironment :one
SELECT e.id::text FROM project_environments e JOIN apps a
 ON a.project_id=e.project_id AND a.account_id=e.account_id
WHERE a.id=sqlc.arg(app_id)::uuid AND e.slug=sqlc.arg(scope)::text AND a.status <> 'deleted'
FOR UPDATE OF e,a;

-- name: LockReviewedRoutePolicy :exec
SELECT 1 FROM project_environment_route_policies
WHERE app_id=sqlc.arg(app_id)::uuid AND environment_slug=sqlc.arg(scope)::text FOR UPDATE;

-- name: ReadDeploymentTrafficScope :one
SELECT (environment_workload_runtime IS NOT NULL)::boolean AS managed, app_id::text,scope FROM deployments WHERE id=sqlc.arg(id)::uuid;

-- name: ListTrafficSiblingsInScope :many
-- aborted_canary is the H5-62 candidate: aborted before its rollout completed.
-- never_served is a live 0% release that has not served since it went live
-- (a release staged with no traffic): serving_ended_at is stamped by trigger
-- whenever a serving row stops serving.
SELECT id::text,traffic_percent,
    (canary_total_steps > 0 AND rollout_state = 'aborted' AND rollout_completed_at IS NULL)::boolean AS aborted_canary,
    (traffic_percent = 0 AND serving_ended_at IS NULL)::boolean AS never_served,
    coalesce(commit_sha, '')::text AS commit_sha,
    (stage_state->'staged_github_check')::jsonb AS staged_github_check
FROM deployments
WHERE app_id=sqlc.arg(app_id)::uuid AND scope=sqlc.arg(scope)::text AND status='live' AND id<>sqlc.arg(id)::uuid ORDER BY id;

-- name: AuthorizeStagedGitHubJob :exec
SELECT set_config('faas.staged_github_checked_deployment', sqlc.arg(deployment_id)::uuid::text, true);

-- name: ReadLiveTrafficSumInScope :one
SELECT coalesce(sum(traffic_percent),0)::bigint FROM deployments
WHERE app_id=sqlc.arg(app_id)::uuid AND scope=sqlc.arg(scope)::text AND status='live';

-- name: DeploymentServedBefore :one
-- Whether a deployment ever took traffic: it serves now, or the
-- deployment_serving_ended_at trigger stamped when it stopped.
SELECT (serving_ended_at IS NOT NULL OR (status = 'live' AND traffic_percent > 0))::boolean AS served
FROM deployments WHERE id = sqlc.arg(id)::uuid;

-- name: ReadReleaseAutomation :one
SELECT * FROM release_automation WHERE app_id = $1;

-- name: LockReleaseAutomationApp :one
SELECT id FROM apps WHERE id = $1 AND status <> 'deleted' FOR UPDATE;

-- name: ReleaseAutomationRollbackPending :one
SELECT (EXISTS (SELECT FROM deployment_rollback_operations WHERE app_id = sqlc.arg(app_id)::uuid
                  AND scope = 'default' AND status NOT IN ('complete', 'failed'))
    OR EXISTS (SELECT FROM deployments WHERE app_id = sqlc.arg(app_id)::uuid
                  AND scope = 'default' AND rollback_prepared_at IS NOT NULL))::boolean;

-- name: SaveReleaseAutomationPolicy :one
INSERT INTO release_automation(app_id, mode, generation, after_revision, rollout)
VALUES (sqlc.arg(app_id), sqlc.arg(mode), 1,
        (SELECT coalesce(max(revision), 0) FROM deployments WHERE app_id = sqlc.arg(app_id) AND scope = 'default'), sqlc.arg(rollout))
ON CONFLICT(app_id) DO UPDATE SET mode = EXCLUDED.mode, rollout = EXCLUDED.rollout, generation = release_automation.generation + 1,
    after_revision = EXCLUDED.after_revision, deployment_id = NULL, phase = '', blocker = '', message = '', next_check_at = clock_timestamp()
RETURNING *;

-- name: ClaimReleaseAutomation :many
WITH due AS (
    SELECT p.app_id FROM release_automation p JOIN apps a ON a.id = p.app_id
    WHERE p.mode = 'enabled' AND p.next_check_at <= clock_timestamp() AND a.status <> 'deleted'
    ORDER BY p.next_check_at, p.app_id LIMIT sqlc.arg(batch_size)::int FOR UPDATE OF p SKIP LOCKED
)
UPDATE release_automation p SET next_check_at = sqlc.arg(lease_until)::timestamptz
FROM due WHERE p.app_id = due.app_id RETURNING p.*;

-- name: CompleteReleaseAutomationCheck :exec
UPDATE release_automation
SET deployment_id = sqlc.narg(deployment_id), phase = sqlc.arg(phase), blocker = sqlc.arg(blocker),
    message = sqlc.arg(message), next_check_at = sqlc.arg(next_at)
WHERE app_id = sqlc.arg(app_id) AND mode = 'enabled' AND generation = sqlc.arg(generation)
  AND next_check_at = sqlc.arg(lease_until);

-- name: LatestReleaseAutomationCandidate :one
SELECT id FROM deployments WHERE app_id = $1 AND scope = 'default'
ORDER BY created_at DESC, id DESC LIMIT 1;

-- name: LockReleaseAutomationFence :one
SELECT release_automation.* FROM release_automation WHERE app_id = $1 FOR UPDATE;

-- name: ClaimAutomaticPromotionProofs :many
WITH due AS (
    SELECT r.app_id, r.attempt_id FROM deployment_promotion_receipts r
    JOIN deployments d ON d.id = r.deployment_id AND d.app_id = r.app_id
    JOIN apps a ON a.id = r.app_id AND a.status = 'active'
    WHERE r.automatic AND r.serving_verification->'production' IS NULL AND r.accepted_at >= sqlc.arg(cutoff)::timestamptz
      AND r.automatic_verify_after <= clock_timestamp() AND d.status = 'live' AND d.traffic_percent = 100
    ORDER BY r.automatic_verify_after, r.accepted_at LIMIT sqlc.arg(batch_size)::int FOR UPDATE OF r SKIP LOCKED
)
UPDATE deployment_promotion_receipts r SET automatic_verify_after = sqlc.arg(lease_until)::timestamptz
FROM due WHERE r.app_id = due.app_id AND r.attempt_id = due.attempt_id RETURNING r.app_id, r.attempt_id;

-- name: NotifyAutomaticPromotionTraffic :exec
SELECT pg_notify('deployment_changed', json_build_object('kind', 'traffic', 'app_id', sqlc.arg(app_id)::uuid,
    'deployment_id', sqlc.arg(deployment_id)::uuid, 'traffic_percent', sqlc.arg(traffic_percent)::int)::text);

-- name: SaveAutomaticStagedCanaryMarker :exec
UPDATE deployments
SET stage_state = jsonb_set(stage_state, '{automatic_staged_canary}', sqlc.arg(marker)::jsonb)
WHERE id = sqlc.arg(id)::uuid;
