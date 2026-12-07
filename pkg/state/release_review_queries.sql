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

-- name: ReleaseDiffPredecessorID :one
-- Use the first-traffic timestamp when recorded and keep the legacy row
-- eligibility rules in sync with state.servedRelease. Named environments can
-- also serve by recorded project release membership at zero weight.
SELECT d.id::text AS id FROM deployments d
LEFT JOIN deployment_first_traffic f ON f.deployment_id = d.id
WHERE d.app_id = sqlc.arg(app_id)::uuid AND d.scope = sqlc.arg(scope)::text
  AND d.created_at < sqlc.arg(before_at)::timestamptz
  AND (((f.recorded_at IS NULL OR f.recorded_at < sqlc.arg(before_at)::timestamptz)
      AND NOT (d.canary_total_steps > 0 AND d.rollout_state = 'aborted' AND d.rollout_completed_at IS NULL)
      AND (d.serving_ended_at IS NOT NULL
        OR (d.status IN ('live', 'superseded') AND d.traffic_percent > 0)
        OR (NOT d.traffic_percent_explicit AND CASE WHEN d.scope <> 'default' THEN
              d.rollout_completed_at IS NOT NULL OR d.status IN ('live', 'superseded')
            ELSE
              d.status = 'superseded' AND (d.rollout_completed_at IS NOT NULL OR d.stage_state IS NULL)
            END)))
    OR (d.scope <> 'default' AND EXISTS (
        SELECT 1 FROM project_release_activation_receipts r
        JOIN apps a ON a.id = d.app_id AND a.project_id = r.project_id
        WHERE r.deployment_id = d.id AND r.environment = d.scope AND r.recorded_at < sqlc.arg(before_at)::timestamptz)))
ORDER BY d.created_at DESC, d.id DESC LIMIT 1;

-- name: ReadDeploymentFirstTraffic :one
SELECT recorded_at, serving_before, entered_at_full_traffic FROM deployment_first_traffic
WHERE deployment_id = sqlc.arg(deployment_id)::uuid;

-- name: RecordProjectReleaseActivation :exec
WITH stamp AS MATERIALIZED (SELECT gen_random_uuid() AS id, clock_timestamp() AS at),
event AS (
    INSERT INTO project_release_activation_events
        (activation_id, environment_id, release_id, previous_release_id, rollback_source_release_id,
         recorded_at, before_members, after_members)
    SELECT stamp.id, e.id, r.id, sqlc.narg(previous_id)::uuid, r.rollback_source_release_id,
           stamp.at, coalesce(members.before, '[]'::jsonb), coalesce(members.after, '[]'::jsonb)
    FROM project_release_sets r
    CROSS JOIN stamp
    JOIN project_environments e ON e.project_id = r.project_id AND e.account_id = r.account_id
      AND e.slug = r.environment_slug
    LEFT JOIN LATERAL (
        SELECT jsonb_agg(jsonb_build_object('app_id', a.id, 'app_slug', a.slug, 'deployment_id', d.id, 'revision', d.revision)
                   ORDER BY member.app_id) FILTER (WHERE member.release_id = sqlc.narg(previous_id)::uuid) AS before,
               jsonb_agg(jsonb_build_object('app_id', a.id, 'app_slug', a.slug, 'deployment_id', d.id, 'revision', d.revision)
                   ORDER BY member.app_id) FILTER (WHERE member.release_id = r.id) AS after
        FROM project_release_members member
        JOIN apps a ON a.id = member.app_id
        JOIN deployments d ON d.id = member.deployment_id AND d.app_id = a.id
        WHERE member.release_id IN (r.id, sqlc.narg(previous_id)::uuid)
    ) members ON true
    WHERE r.id = sqlc.arg(release_id)::uuid AND r.active
)
INSERT INTO project_release_activation_receipts
    (activation_id, deployment_id, project_id, release_id, previous_release_id, previous_deployment_id,
     previous_activation_id, environment, recorded_at, serving_before)
SELECT stamp.id, next.deployment_id, r.project_id, r.id, sqlc.narg(previous_id)::uuid, previous.deployment_id,
       previous_activation.activation_id, r.environment_slug, stamp.at, coalesce(fallback.routes, '[]'::jsonb)
FROM project_release_sets r CROSS JOIN stamp
JOIN project_release_members next ON next.release_id = r.id
LEFT JOIN project_release_members previous ON previous.release_id = sqlc.narg(previous_id)::uuid
 AND previous.app_id = next.app_id
LEFT JOIN LATERAL (
    SELECT a.activation_id FROM project_release_activation_receipts a
     WHERE a.deployment_id = previous.deployment_id AND a.project_id = r.project_id
       AND a.environment = r.environment_slug AND a.recorded_at < stamp.at
     ORDER BY a.recorded_at DESC, a.activation_id DESC LIMIT 1
) previous_activation ON true
LEFT JOIN LATERAL (
    SELECT jsonb_agg(jsonb_build_object('deployment_id', d.id, 'revision', d.revision, 'scope', d.scope,
                    'traffic_percent', d.traffic_percent) ORDER BY d.traffic_percent DESC, d.id) AS routes,
           count(*) AS count, count(*) FILTER (WHERE d.id = next.deployment_id) AS same
    FROM deployments d
    WHERE sqlc.narg(previous_id)::uuid IS NULL
      AND d.app_id = next.app_id AND d.status = 'live' AND d.traffic_percent > 0
      AND d.scope = CASE WHEN r.environment_slug = 'production' AND NOT EXISTS (
         SELECT 1 FROM deployments named WHERE named.app_id = next.app_id AND named.scope = 'production'
          AND named.status = 'live' AND named.traffic_percent > 0
      ) THEN 'default' ELSE r.environment_slug END
) fallback ON true
WHERE r.id = sqlc.arg(release_id)::uuid AND r.active
  AND previous.deployment_id IS DISTINCT FROM next.deployment_id
  AND NOT (fallback.count = 1 AND fallback.same = 1);

-- name: ReadDeploymentProjectActivation :one
SELECT r.activation_id, r.release_id, r.previous_release_id, r.previous_deployment_id, r.previous_activation_id,
       r.environment, r.recorded_at, r.serving_before
FROM project_release_activation_receipts r
JOIN deployments d ON d.id = r.deployment_id
JOIN apps a ON a.id = d.app_id AND a.project_id = r.project_id
WHERE r.deployment_id = sqlc.arg(deployment_id)::uuid AND a.id = sqlc.arg(app_id)::uuid
  AND a.account_id = sqlc.arg(account_id)::uuid
  AND CASE WHEN sqlc.narg(activation_id)::uuid IS NOT NULL THEN
      r.activation_id = sqlc.narg(activation_id)::uuid OR r.release_id = sqlc.narg(activation_id)::uuid
    ELSE NOT EXISTS (SELECT 1 FROM deployment_first_traffic f
                     WHERE f.deployment_id = r.deployment_id AND f.recorded_at <= r.recorded_at)
    END
ORDER BY (r.activation_id = sqlc.narg(activation_id)::uuid) DESC NULLS LAST, r.recorded_at, r.activation_id
LIMIT 1;

-- name: ReadProjectActivationBaselineSnapshot :one
SELECT r.baseline_snapshot
FROM project_release_activation_receipts r
JOIN deployments d ON d.id = r.deployment_id
JOIN apps a ON a.id = d.app_id AND a.project_id = r.project_id
WHERE r.deployment_id = sqlc.arg(deployment_id)::uuid AND a.id = sqlc.arg(app_id)::uuid
  AND a.account_id = sqlc.arg(account_id)::uuid AND r.activation_id = sqlc.arg(activation_id)::uuid
  AND r.baseline_snapshot->>'version' = '1';

-- name: ListDeploymentProjectActivations :many
SELECT r.activation_id, r.release_id, r.previous_release_id, r.previous_deployment_id, r.previous_activation_id,
       r.environment, r.recorded_at, r.serving_before,
       (previous.id IS NOT NULL AND previous.deleted_at IS NULL)::boolean AS baseline_available,
       coalesce(previous.revision, CASE WHEN r.baseline_snapshot->>'version' = '1'
           THEN (r.baseline_snapshot->>'revision')::integer END, 0)::integer AS baseline_revision,
       coalesce(r.baseline_snapshot->>'version' = '1', false)::boolean AS baseline_retained,
       (EXISTS (
          SELECT 1 FROM project_release_activation_receipts earlier
          WHERE earlier.deployment_id = r.deployment_id AND earlier.project_id = r.project_id
            AND (earlier.recorded_at, earlier.activation_id) < (r.recorded_at, r.activation_id)
        ) OR (r.previous_release_id IS NOT NULL AND EXISTS (
          SELECT 1 FROM deployment_first_traffic f
          WHERE f.deployment_id = r.deployment_id AND f.recorded_at < r.recorded_at
        )))::boolean AS reactivation
FROM project_release_activation_receipts r
JOIN deployments d ON d.id = r.deployment_id
JOIN apps a ON a.id = d.app_id AND a.project_id = r.project_id
LEFT JOIN deployments previous ON previous.app_id = a.id
  AND previous.id = coalesce(r.previous_deployment_id,
      CASE WHEN jsonb_array_length(r.serving_before) = 1
           THEN (r.serving_before->0->>'deployment_id')::uuid END)
WHERE r.deployment_id = sqlc.arg(deployment_id)::uuid AND a.id = sqlc.arg(app_id)::uuid
  AND a.account_id = sqlc.arg(account_id)::uuid
  AND (sqlc.narg(before_at)::timestamptz IS NULL
       OR (r.recorded_at, r.activation_id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY r.recorded_at DESC, r.activation_id DESC
LIMIT sqlc.arg(page_limit)::integer;

-- name: ReadDeploymentFirstTrafficFlags :one
WITH subject AS (
    SELECT d.id AS deployment_id, a.account_id, a.project_id FROM deployments d
    JOIN apps a ON a.id = d.app_id
    WHERE d.id = sqlc.arg(deployment_id)::uuid AND a.id = sqlc.arg(app_id)::uuid
      AND a.account_id = sqlc.arg(account_id)::uuid
), receipts AS (
    SELECT f.recorded_at, f.flag_project_id AS project_id, f.flag_environment_id, f.flag_version, NULL::uuid AS activation_id
    FROM subject s JOIN deployment_first_traffic f ON f.deployment_id = s.deployment_id
    WHERE sqlc.narg(activation_id)::uuid IS NULL
    UNION ALL
    SELECT r.recorded_at, r.project_id, r.flag_environment_id, r.flag_version, r.activation_id
    FROM subject s JOIN project_release_activation_receipts r ON r.deployment_id = s.deployment_id
    WHERE sqlc.narg(activation_id)::uuid IS NULL OR r.activation_id = sqlc.narg(activation_id)::uuid
)
SELECT receipt.recorded_at, receipt.flag_version, v.config
FROM subject s JOIN receipts receipt ON receipt.project_id = s.project_id
LEFT JOIN feature_flag_versions v ON v.project_id = receipt.project_id
 AND v.environment_id = receipt.flag_environment_id AND v.version = receipt.flag_version AND v.account_id = s.account_id
WHERE receipt.flag_version IS NOT NULL
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR receipt.recorded_at < sqlc.narg(before_at)::timestamptz)
ORDER BY receipt.recorded_at, receipt.activation_id NULLS FIRST LIMIT 1;

-- name: ReadDeploymentRuntimeConfig :one
SELECT recorded_at, entries FROM deployment_runtime_config_evidence
WHERE deployment_id = sqlc.arg(deployment_id)::uuid AND jsonb_typeof(entries) = 'object';

-- name: ReadReleaseTaskPostgresBindings :one
SELECT bindings FROM deployment_release_postgres_evidence
WHERE deployment_id = sqlc.arg(deployment_id)::uuid;

-- name: RecordReleaseTaskPostgresBindings :exec
INSERT INTO deployment_release_postgres_evidence (deployment_id, bindings)
VALUES (sqlc.arg(deployment_id)::uuid, sqlc.arg(bindings)::jsonb)
ON CONFLICT (deployment_id) DO NOTHING;

-- name: RecordMigrationTaskPostgresBindings :exec
UPDATE migration_task_postgres_evidence
SET bindings = sqlc.arg(bindings)::jsonb
WHERE task_id = sqlc.arg(task_id)::uuid AND bindings = 'null'::jsonb;

-- name: ReadMigrationTaskPostgresBindings :one
SELECT bindings FROM migration_task_postgres_evidence
WHERE task_id = sqlc.arg(task_id)::uuid;

-- name: ReadDeploymentRolloutStages :many
SELECT id::text, step, target_percent, started_at, ended_at
FROM deployment_rollout_stages
WHERE app_id = sqlc.arg(app_id)::uuid
  AND baseline_id = sqlc.arg(baseline_id)::uuid
  AND target_id = sqlc.arg(target_id)::uuid
  AND (sqlc.narg(stage_id)::uuid IS NULL OR id = sqlc.narg(stage_id)::uuid)
  AND (sqlc.arg(step)::integer = 0 OR step = sqlc.arg(step)::integer)
ORDER BY started_at DESC, id DESC
LIMIT sqlc.arg(stage_limit)::integer;
