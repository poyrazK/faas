-- name: LockCachePublicationApp :exec
SELECT pg_advisory_xact_lock(hashtextextended('cache-publication:' || sqlc.arg(app_id)::text, 0));

-- name: LockCacheDeployApp :one
SELECT id FROM apps WHERE id = sqlc.arg(app_id)::uuid AND status <> 'deleted' FOR UPDATE;

-- name: TryLockCacheDeployAdmission :one
SELECT pg_try_advisory_xact_lock(711901248674)::boolean;

-- name: GetCacheDeployPlan :one
SELECT * FROM response_cache_deploy_plans WHERE app_id = sqlc.arg(app_id)::uuid;

-- name: ListCacheSavedChecks :many
SELECT * FROM response_cache_saved_checks
WHERE app_id = sqlc.arg(app_id)::uuid
ORDER BY created_at, id;

-- name: GetCacheSavedCheck :one
SELECT * FROM response_cache_saved_checks
WHERE app_id = sqlc.arg(app_id)::uuid AND id = sqlc.arg(check_id)::uuid;

-- name: FindCacheSavedCheckForUpdate :one
SELECT * FROM response_cache_saved_checks
WHERE app_id = sqlc.arg(app_id)::uuid AND rule_id = sqlc.arg(rule_id)::uuid
  AND host = sqlc.arg(host)::text AND path = sqlc.arg(path)::text
ORDER BY created_at, id
LIMIT 1
FOR UPDATE;

-- name: InsertCacheSavedCheck :one
INSERT INTO response_cache_saved_checks (app_id, rule_id, host, path, expected_content_version)
VALUES (sqlc.arg(app_id)::uuid, sqlc.arg(rule_id)::uuid, sqlc.arg(host)::text, sqlc.arg(path)::text,
        sqlc.arg(expected_content_version)::text)
RETURNING *;

-- name: SetCacheSavedCheckVersion :one
UPDATE response_cache_saved_checks
SET expected_content_version = sqlc.arg(expected_content_version)::text
WHERE app_id = sqlc.arg(app_id)::uuid AND id = sqlc.arg(check_id)::uuid
RETURNING *;

-- name: RecordCacheSavedCheckRun :one
UPDATE response_cache_saved_checks
SET last_run = CASE WHEN checked_at IS NULL OR checked_at <= sqlc.arg(checked_at)::timestamptz
                   THEN sqlc.arg(last_run)::jsonb ELSE last_run END,
    checked_at = GREATEST(checked_at, sqlc.arg(checked_at)::timestamptz)
WHERE app_id = sqlc.arg(app_id)::uuid AND id = sqlc.arg(check_id)::uuid
RETURNING *;

-- name: DeleteCacheSavedCheck :execrows
DELETE FROM response_cache_saved_checks
WHERE app_id = sqlc.arg(app_id)::uuid AND id = sqlc.arg(check_id)::uuid;

-- name: SetCacheDeployPlan :one
INSERT INTO response_cache_deploy_plans (app_id, host, routes, allow_wake, retain_previous, notification_channel_ids, canary_preparation_policy, refill_after_wake, wake_refill_enabled_at)
VALUES (sqlc.arg(app_id)::uuid, sqlc.arg(host)::text, sqlc.arg(routes)::jsonb,
        sqlc.arg(allow_wake)::boolean, sqlc.arg(retain_previous)::boolean, sqlc.arg(notification_channel_ids)::uuid[], sqlc.arg(canary_preparation_policy)::text, sqlc.arg(refill_after_wake)::boolean,
        CASE WHEN sqlc.arg(refill_after_wake)::boolean THEN clock_timestamp() END)
ON CONFLICT (app_id) DO UPDATE SET
    host = EXCLUDED.host, routes = EXCLUDED.routes, allow_wake = EXCLUDED.allow_wake,
    retain_previous = EXCLUDED.retain_previous, notification_channel_ids = EXCLUDED.notification_channel_ids,
    canary_preparation_policy = EXCLUDED.canary_preparation_policy, refill_after_wake = EXCLUDED.refill_after_wake,
    wake_refill_enabled_at = CASE
        WHEN EXCLUDED.refill_after_wake AND response_cache_deploy_plans.refill_after_wake
        THEN response_cache_deploy_plans.wake_refill_enabled_at ELSE EXCLUDED.wake_refill_enabled_at END,
    wake_refill_controls = coalesce((
        SELECT jsonb_object_agg(saved.key, saved.value)
        FROM jsonb_each(response_cache_deploy_plans.wake_refill_controls) saved
        JOIN jsonb_to_recordset(EXCLUDED.routes) AS route(rule_id uuid) ON saved.key = route.rule_id::text
    ), '{}'::jsonb),
    updated_at = CASE WHEN (response_cache_deploy_plans.host, response_cache_deploy_plans.routes,
        response_cache_deploy_plans.allow_wake, response_cache_deploy_plans.retain_previous, response_cache_deploy_plans.canary_preparation_policy)
        IS DISTINCT FROM (EXCLUDED.host, EXCLUDED.routes, EXCLUDED.allow_wake, EXCLUDED.retain_previous, EXCLUDED.canary_preparation_policy)
        THEN clock_timestamp() ELSE response_cache_deploy_plans.updated_at END
RETURNING *;

-- name: DeleteCacheDeployPlan :exec
DELETE FROM response_cache_deploy_plans WHERE app_id = sqlc.arg(app_id)::uuid;

-- name: NextCacheDeployTarget :one
WITH expired_preparations AS (
    SELECT p.id, p.app_id, p.target_deployment_id
    FROM response_cache_publications p JOIN response_cache_preparations prep ON prep.publication_id = p.id
    WHERE p.state = 'failed' AND p.reason = 'preparation_expired'
)
SELECT t.app_id, t.deployment_id, t.updated_at, t.activated_at::timestamptz AS cutover_at, expired.id AS fallback_of
FROM response_cache_deploy_targets t JOIN response_cache_deploy_plans plan ON plan.app_id = t.app_id
LEFT JOIN expired_preparations expired ON expired.app_id = t.app_id AND expired.target_deployment_id = t.deployment_id
WHERE t.activated_at > t.updated_at AND t.activated_at > now() - interval '15 minutes'
  AND (sqlc.arg(group_ready)::boolean OR jsonb_array_length(plan.routes) = 1)
  AND NOT EXISTS (SELECT 1 FROM response_cache_rollback_targets r
      WHERE r.app_id = t.app_id AND r.deployment_id = t.deployment_id AND r.activated_at = t.activated_at)
  AND NOT EXISTS (
    SELECT 1 FROM response_cache_publications p
    WHERE p.app_id = t.app_id AND p.target_deployment_id = t.deployment_id AND p.id IS DISTINCT FROM expired.id
  )
  AND NOT EXISTS (
    SELECT 1 FROM response_cache_publications p
    WHERE p.app_id = t.app_id AND p.target_deployment_id IS NULL
      AND (p.created_at > now() - interval '10 seconds'
        OR (p.created_at > now() - interval '15 minutes' AND p.state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'verified_queued', 'verified_waiting_for_app'))
        OR (p.state = 'refreshing' AND p.lease_until > now())
        OR (p.state = 'publishing' AND p.fresh_until > now()))
      AND EXISTS (
        SELECT 1 FROM jsonb_to_recordset(plan.routes) AS r(rule_id uuid, path text)
          JOIN response_cache_publication_members m ON m.publication_id = p.id
        WHERE m.rule_id = r.rule_id OR (p.host = plan.host AND m.request_path = r.path)
      )
  )
ORDER BY t.activated_at, t.app_id LIMIT 1;

-- name: CachePreparationBaseline :one
SELECT coalesce((SELECT max(c.id) FROM response_cache_purge_change_log c WHERE c.app_id = p.app_id), 0)::bigint AS baseline_revision
FROM response_cache_deploy_plans p JOIN deployments d ON d.app_id = p.app_id
JOIN apps a ON a.id = p.app_id JOIN accounts ac ON ac.id = a.account_id
WHERE p.app_id = sqlc.arg(app_id)::uuid AND d.id = sqlc.arg(deployment_id)::uuid
    AND p.updated_at = sqlc.arg(plan_updated_at)::timestamptz
    AND a.status <> 'deleted' AND a.visibility <> 'internal' AND ac.plan IN ('hobby', 'pro', 'scale')
    AND d.status = 'live' AND d.deleted_at IS NULL AND d.traffic_percent = 0
    AND coalesce(nullif(d.scope, ''), 'default') IN ('default', 'production');

-- name: LockScheduledCachePreparation :one
-- Prevent a gateway from saving after this schedule was moved or cancelled.
SELECT id FROM scheduled_releases
WHERE id = sqlc.arg(schedule_id)::uuid AND app_id = sqlc.arg(app_id)::uuid
    AND deployment_id = sqlc.arg(deployment_id)::uuid AND state = 'scheduled'
    AND cache_plan_version = sqlc.arg(plan_version)::text
    AND cache_claim_id = sqlc.arg(claim_id)::uuid AND cache_claim_until > clock_timestamp()
FOR UPDATE;

-- name: SaveCachePreparation :one
INSERT INTO response_cache_preparations (app_id, deployment_id, plan_updated_at, baseline_revision, expires_at, payload, promotion_only, edge_stage_id, edge_attempt_id, scheduled_release_id)
VALUES (sqlc.arg(app_id)::uuid, sqlc.arg(deployment_id)::uuid, sqlc.arg(plan_updated_at)::timestamptz,
    sqlc.arg(baseline_revision)::bigint, sqlc.arg(expires_at)::timestamptz, sqlc.arg(payload)::bytea, sqlc.arg(promotion_only)::boolean, sqlc.narg(edge_stage_id)::uuid, sqlc.narg(edge_attempt_id)::uuid, sqlc.narg(scheduled_release_id)::uuid)
ON CONFLICT (app_id) WHERE publication_id IS NULL DO UPDATE
SET deployment_id = EXCLUDED.deployment_id, plan_updated_at = EXCLUDED.plan_updated_at,
    baseline_revision = EXCLUDED.baseline_revision, prepared_at = now(),
    expires_at = EXCLUDED.expires_at, payload = EXCLUDED.payload, promotion_only = EXCLUDED.promotion_only, edge_stage_id = EXCLUDED.edge_stage_id, edge_attempt_id = EXCLUDED.edge_attempt_id,
    scheduled_release_id = EXCLUDED.scheduled_release_id
RETURNING prepared_at, expires_at;

-- name: GetPendingCachePreparation :one
SELECT id, prepared_at, expires_at, payload, edge_stage_id FROM response_cache_preparations p
WHERE p.app_id = sqlc.arg(app_id)::uuid AND p.deployment_id = sqlc.arg(deployment_id)::uuid
    AND p.plan_updated_at = sqlc.arg(plan_updated_at)::timestamptz
    AND p.publication_id IS NULL AND p.promotion_only = sqlc.arg(promotion_only)::boolean AND p.expires_at > clock_timestamp() + interval '10 seconds'
    AND NOT EXISTS (
        SELECT 1 FROM apps a JOIN project_release_canaries c ON c.project_id = a.project_id AND c.account_id = a.account_id
        WHERE a.id = p.app_id AND c.status IN ('running', 'needs_operator')
    )
    AND NOT EXISTS (SELECT 1 FROM response_cache_purge_change_log c WHERE c.app_id = p.app_id AND c.id > p.baseline_revision);

-- name: ReadCacheStagingProgress :one
WITH preparation AS MATERIALIZED (
    SELECT p.id, p.edge_stage_id FROM response_cache_preparations p
    JOIN response_cache_deploy_plans plan ON plan.app_id = p.app_id AND plan.updated_at = p.plan_updated_at
    WHERE p.app_id = sqlc.arg(app_id)::uuid AND p.deployment_id = sqlc.arg(deployment_id)::uuid
      AND CASE WHEN sqlc.arg(by_attempt)::boolean THEN p.edge_attempt_id ELSE p.edge_stage_id END = sqlc.arg(identity)::uuid
      AND p.edge_stage_id IS NOT NULL AND p.publication_id IS NULL
      AND p.expires_at > clock_timestamp() + interval '10 seconds'
      AND NOT EXISTS (SELECT 1 FROM response_cache_purge_change_log c WHERE c.app_id = p.app_id AND c.id > p.baseline_revision)
)
SELECT EXISTS (SELECT 1 FROM preparation) AS prepared,
       count(n.name)::integer AS serving_gateways,
       count(a.node_name) FILTER (
           WHERE o.reported_at BETWEEN clock_timestamp() - make_interval(secs => sqlc.arg(freshness_seconds)::double precision) AND clock_timestamp()
       )::integer AS ready_gateways
FROM compute_nodes n
LEFT JOIN gateway_traffic_runtime_observations o ON o.node_name = n.name
LEFT JOIN preparation p ON true
LEFT JOIN response_cache_preparation_gateways a ON a.preparation_id = p.id AND a.node_name = n.name
    AND a.stage_id = p.edge_stage_id AND a.boot_id = o.boot_id AND a.generation = o.generation
WHERE n.active AND n.role IN ('compute-only', 'compute-node')
    AND n.gateway_target_url IS NOT NULL AND btrim(n.gateway_target_url) <> '';

-- name: LockCacheStagingTopology :exec
LOCK TABLE compute_nodes IN SHARE MODE;

-- name: LockCacheStagingGatewayEpochs :exec
SELECT o.node_name FROM gateway_traffic_runtime_observations o JOIN compute_nodes n ON n.name = o.node_name
WHERE n.active AND n.role IN ('compute-only', 'compute-node')
    AND n.gateway_target_url IS NOT NULL AND btrim(n.gateway_target_url) <> ''
ORDER BY o.node_name FOR SHARE OF o;

-- name: ListPendingCacheStages :many
SELECT p.app_id, p.deployment_id, p.edge_stage_id, p.expires_at, p.payload
FROM response_cache_preparations p JOIN response_cache_deploy_plans plan ON plan.app_id = p.app_id AND plan.updated_at = p.plan_updated_at
WHERE p.edge_stage_id IS NOT NULL AND p.publication_id IS NULL AND p.expires_at > now() + interval '10 seconds'
    AND NOT EXISTS (SELECT 1 FROM response_cache_purge_change_log c WHERE c.app_id = p.app_id AND c.id > p.baseline_revision)
    AND p.baseline_revision <= coalesce((
        SELECT o.last_change_id FROM gateway_traffic_policy_observations o WHERE o.node_name = sqlc.arg(node_name)::text
          AND o.policy_kind = 'cache_purge' AND o.boot_id = sqlc.arg(boot_id)::uuid AND o.generation = sqlc.arg(generation)::bigint
    ), 0)
    AND NOT EXISTS (SELECT 1 FROM response_cache_preparation_gateways a WHERE a.preparation_id = p.id
        AND a.node_name = sqlc.arg(node_name)::text AND a.stage_id = p.edge_stage_id
        AND a.generation = sqlc.arg(generation)::bigint AND a.boot_id = sqlc.arg(boot_id)::uuid)
ORDER BY p.prepared_at, p.id LIMIT 8;

-- name: AcknowledgeCacheStage :exec
INSERT INTO response_cache_preparation_gateways (preparation_id, node_name, stage_id, boot_id, generation)
SELECT p.id, o.node_name, p.edge_stage_id, o.boot_id, o.generation
FROM response_cache_preparations p
JOIN gateway_traffic_runtime_observations o ON o.node_name = sqlc.arg(node_name)::text
WHERE p.app_id = sqlc.arg(app_id)::uuid AND p.edge_stage_id = sqlc.arg(stage_id)::uuid AND p.publication_id IS NULL
    AND p.expires_at > now() + interval '10 seconds'
    AND o.boot_id = sqlc.arg(boot_id)::uuid AND o.generation = sqlc.arg(generation)::bigint
    AND p.baseline_revision <= coalesce((
        SELECT w.last_change_id FROM gateway_traffic_policy_observations w WHERE w.node_name = o.node_name
          AND w.policy_kind = 'cache_purge' AND w.boot_id = o.boot_id AND w.generation = o.generation
    ), 0)
FOR SHARE OF p
ON CONFLICT (preparation_id, node_name) DO UPDATE SET stage_id = EXCLUDED.stage_id, boot_id = EXCLUDED.boot_id, generation = EXCLUDED.generation;

-- name: ReadCommittedCacheStage :one
SELECT p.payload FROM response_cache_committed_edge_stages c
JOIN response_cache_publications p ON p.revision = c.revision
WHERE c.app_id = sqlc.arg(app_id)::uuid AND c.deployment_id = sqlc.arg(deployment_id)::uuid
    AND c.edge_stage_id = sqlc.arg(stage_id)::uuid AND c.revision = sqlc.arg(revision)::bigint;

-- name: GetCachePreparationExpiry :one
SELECT p.expires_at FROM response_cache_preparations p
WHERE p.app_id = sqlc.arg(app_id)::uuid AND p.deployment_id = sqlc.arg(deployment_id)::uuid
    AND p.plan_updated_at = sqlc.arg(plan_updated_at)::timestamptz
    AND p.publication_id IS NULL AND NOT p.promotion_only AND p.expires_at > now() + interval '10 seconds'
    AND NOT EXISTS (SELECT 1 FROM response_cache_purge_change_log c WHERE c.app_id = p.app_id AND c.id > p.baseline_revision);

-- name: ActivateCachePreparation :execrows
UPDATE response_cache_publications SET state = 'publishing', revision = sqlc.arg(revision)::bigint,
    payload = sqlc.arg(payload)::bytea, fresh_until = sqlc.arg(expires_at)::timestamptz,
    retain_until = sqlc.arg(expires_at)::timestamptz, published_at = now()
WHERE id = sqlc.arg(publication_id)::uuid AND state = 'deploy_queued'
    AND sqlc.arg(expires_at)::timestamptz > clock_timestamp() + interval '10 seconds';

-- name: ConsumeCachePreparation :exec
UPDATE response_cache_preparations SET publication_id = sqlc.arg(publication_id)::uuid,
    cutover_at = sqlc.arg(cutover_at)::timestamptz, payload = NULL
WHERE id = sqlc.arg(id)::uuid AND publication_id IS NULL;

-- name: GetUsedCachePreparation :one
SELECT CASE WHEN prep.publication_id = p.id THEN prep.prepared_at END::timestamptz AS prepared_at, prep.cutover_at
FROM response_cache_publications p
JOIN response_cache_preparations prep ON prep.publication_id = p.id OR prep.publication_id = p.retry_of
WHERE p.id = sqlc.arg(publication_id)::uuid
ORDER BY (prep.publication_id = p.id) DESC LIMIT 1;

-- name: DropPendingCachePreparation :exec
DELETE FROM response_cache_preparations
WHERE app_id = sqlc.arg(app_id)::uuid AND deployment_id = sqlc.arg(deployment_id)::uuid AND publication_id IS NULL;

-- name: PruneCachePreparations :exec
DELETE FROM response_cache_preparations WHERE publication_id IS NULL AND expires_at <= now();

-- name: CacheDeployTargetCurrent :one
SELECT EXISTS (
  SELECT 1 FROM response_cache_deploy_targets t
  WHERE t.app_id = sqlc.arg(app_id)::uuid AND t.deployment_id = sqlc.arg(deployment_id)::uuid
    AND t.updated_at = sqlc.arg(plan_updated_at)::timestamptz
    AND (sqlc.narg(rollback_operation_id)::uuid IS NULL OR t.activated_at = sqlc.narg(cutover_at)::timestamptz)
)::boolean;

-- name: GetPreparedPromotionCutover :one
SELECT t.activated_at::timestamptz AS cutover_at FROM response_cache_deploy_targets t
WHERE t.app_id = sqlc.arg(app_id)::uuid AND t.deployment_id = sqlc.arg(deployment_id)::uuid
    AND t.updated_at = sqlc.arg(plan_updated_at)::timestamptz AND t.activated_at > t.updated_at;

-- name: CloseObsoleteCacheDeployPublications :exec
UPDATE response_cache_publications p SET state = 'failed',
    reason = CASE WHEN p.created_at <= now() - interval '15 minutes' THEN 'expired'
        WHEN p.state = 'refreshing' AND p.lease_until <= now() THEN 'interrupted'
        WHEN p.state = 'publishing' AND p.fresh_until <= now() AND EXISTS (
            SELECT 1 FROM response_cache_preparations prep WHERE prep.publication_id = p.id
        ) THEN 'preparation_expired'
        WHEN p.state = 'publishing' AND p.fresh_until <= now() THEN 'replacement_unavailable'
        ELSE 'deployment_superseded' END,
    lease_until = NULL
WHERE p.target_deployment_id IS NOT NULL
  AND p.state IN ('deploy_queued', 'deploy_waiting_for_app', 'refreshing', 'publishing')
  AND (p.created_at <= now() - interval '15 minutes'
       OR (p.state = 'refreshing' AND p.lease_until <= now())
       OR (p.state = 'publishing' AND p.fresh_until <= now())
       OR NOT EXISTS (
          SELECT 1 FROM response_cache_deploy_targets t WHERE t.app_id = p.app_id
            AND t.deployment_id = p.target_deployment_id AND t.updated_at = p.deploy_plan_updated_at
            AND (p.rollback_operation_id IS NULL OR t.activated_at = p.cutover_at)
       ));

-- name: GetCacheDeploymentPublication :one
SELECT p.* FROM (
    SELECT * FROM response_cache_publications
    WHERE app_id = sqlc.arg(app_id)::uuid AND target_deployment_id = sqlc.arg(deployment_id)::uuid
      AND (sqlc.narg(receipt_id)::uuid IS NULL OR id = sqlc.narg(receipt_id)::uuid)
    ORDER BY created_at DESC, id DESC LIMIT 1
) anchor
LEFT JOIN response_cache_publications reversal ON reversal.undo_of = anchor.id AND sqlc.narg(receipt_id)::uuid IS NULL
JOIN response_cache_publications p ON p.id = coalesce(reversal.id, anchor.id);

-- name: GetCacheDeploymentRetry :one
SELECT * FROM response_cache_publications WHERE retry_of = sqlc.arg(receipt_id)::uuid;

-- name: CacheDeployRetryAvailable :one
SELECT EXISTS (
    SELECT 1 FROM response_cache_publications p
    JOIN response_cache_deploy_targets t ON t.app_id = p.app_id AND t.deployment_id = p.target_deployment_id
        AND t.updated_at = p.deploy_plan_updated_at AND (p.rollback_operation_id IS NULL OR t.activated_at = p.cutover_at)
    WHERE p.id = sqlc.arg(receipt_id)::uuid AND p.state = 'failed' AND p.reason NOT IN ('', 'deployment_superseded')
      AND NOT EXISTS (SELECT 1 FROM response_cache_publications retry WHERE retry.retry_of = p.id)
)::boolean;

-- name: ExpireCachePublications :exec
UPDATE response_cache_publications SET state = 'failed', reason = 'expired'
WHERE app_id = sqlc.arg(app_id)::uuid AND
    ((state = 'refreshing' AND lease_until < now()) OR
     (state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'verified_queued', 'verified_waiting_for_app', 'deploy_queued', 'deploy_waiting_for_app') AND created_at < now() - interval '15 minutes'));

-- name: CachePublicationInProgress :one
SELECT EXISTS (SELECT 1 FROM response_cache_publications
    WHERE app_id = sqlc.arg(app_id)::uuid AND id IS DISTINCT FROM sqlc.narg(exclude_id)::uuid
    AND NOT (target_deployment_id IS NOT NULL AND state = 'failed'
        AND (reason = 'deployment_superseded' OR sqlc.arg(is_deployment_refresh)::boolean))
    AND (sqlc.narg(rollback_target)::uuid IS NULL
        OR target_deployment_id IS NULL
        OR target_deployment_id = sqlc.narg(rollback_target)::uuid AND cutover_at = sqlc.narg(cutover_at)::timestamptz)
    AND EXISTS (
        SELECT 1 FROM response_cache_publication_members m
        WHERE m.publication_id = response_cache_publications.id AND (
            m.rule_id = ANY(sqlc.arg(rule_ids)::uuid[]) OR
            (response_cache_publications.host = sqlc.arg(host)::text
                AND m.request_path = ANY(sqlc.arg(request_paths)::text[]))
        )
    ) AND (created_at > now() - interval '10 seconds'
        OR state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'verified_queued', 'verified_waiting_for_app', 'deploy_queued', 'deploy_waiting_for_app', 'refreshing')
        OR (state = 'publishing' AND (published_at > now() - interval '10 seconds'
            OR (additional_routes <> '[]'::jsonb AND fresh_until > now())))));

-- name: CreateCachePublication :one
INSERT INTO response_cache_publications (app_id, rule_id, rule_updated_at, host, request_path, allow_wake, baseline_revision, additional_routes, expected_release_id, target_deployment_id, deploy_plan_updated_at, retry_of, cutover_at, rollback_operation_id, state)
VALUES (sqlc.arg(app_id)::uuid, sqlc.arg(rule_id)::uuid, sqlc.arg(rule_updated_at), sqlc.arg(host),
    sqlc.arg(request_path), sqlc.arg(allow_wake),
    (SELECT coalesce(max(id), 0) FROM response_cache_purge_change_log WHERE app_id = sqlc.arg(app_id)::uuid), sqlc.arg(additional_routes)::jsonb,
    sqlc.arg(expected_release_id)::text, sqlc.narg(target_deployment_id)::uuid, sqlc.narg(deploy_plan_updated_at)::timestamptz, sqlc.narg(retry_of)::uuid, sqlc.narg(cutover_at)::timestamptz, sqlc.narg(rollback_operation_id)::uuid,
    CASE WHEN sqlc.narg(target_deployment_id)::uuid IS NOT NULL THEN 'deploy_queued'
        WHEN sqlc.arg(expected_release_id)::text <> '' THEN 'verified_queued'
        WHEN sqlc.arg(additional_routes)::jsonb <> '[]'::jsonb THEN 'group_queued' ELSE 'queued' END)
RETURNING *;

-- name: CaptureCachePublicationUndo :exec
INSERT INTO response_cache_publication_undo (publication_id, source_id, payload)
SELECT p.id, s.id, s.payload
FROM response_cache_publications p
JOIN response_cache_publications s ON s.app_id = p.app_id AND s.host = p.host
WHERE p.id = sqlc.arg(publication_id)::uuid AND s.state = 'active' AND s.confirmed_at IS NOT NULL AND s.undo_of IS NULL
    AND (s.expected_release_id <> '' OR s.target_deployment_id IS NOT NULL) AND s.published_at > now() - interval '15 minutes'
    AND s.payload IS NOT NULL AND s.retain_until > now()
    AND (SELECT count(*) FROM response_cache_publication_members WHERE publication_id = s.id)
        = (SELECT count(*) FROM response_cache_publication_members WHERE publication_id = p.id)
    AND NOT EXISTS (
        SELECT 1 FROM response_cache_publication_members m WHERE m.publication_id = p.id
        AND NOT EXISTS (
            SELECT 1 FROM response_cache_publication_current_members c
            JOIN response_cache_publication_members n USING (publication_id, rule_id, request_path)
            WHERE c.publication_id = s.id AND c.rule_id = m.rule_id
                AND c.request_path = m.request_path AND n.rule_updated_at = m.rule_updated_at
        )
    )
ORDER BY s.revision DESC LIMIT 1;

-- name: CachePublicationUndoInfo :one
SELECT coalesce(nullif(a.expected_release_id, ''), src.target_deployment_id::text, '')::text AS expected_release_id,
       a.published_at, a.expires_at::timestamptz AS expires_at
FROM response_cache_publication_available_undo a
JOIN response_cache_publications src ON src.id = a.source_id
JOIN response_cache_publications p ON p.id = a.publication_id
WHERE a.publication_id = sqlc.arg(publication_id)::uuid AND p.rollback_operation_id IS NULL
  AND (p.target_deployment_id IS NULL OR EXISTS (
      SELECT 1 FROM response_cache_deploy_targets t WHERE t.app_id = p.app_id AND t.deployment_id = p.target_deployment_id
        AND t.updated_at = p.deploy_plan_updated_at
  ));

-- name: CachePublicationUndoPayload :one
SELECT a.source_id, coalesce(nullif(a.expected_release_id, ''), src.target_deployment_id::text, '')::text AS expected_release_id,
       a.expires_at::timestamptz AS expires_at, u.payload
FROM response_cache_publication_available_undo a
JOIN response_cache_publication_undo u USING (publication_id)
JOIN response_cache_publications src ON src.id = a.source_id
JOIN response_cache_publications p ON p.id = a.publication_id
WHERE a.publication_id = sqlc.arg(publication_id)::uuid AND p.rollback_operation_id IS NULL
  AND (p.target_deployment_id IS NULL OR EXISTS (
      SELECT 1 FROM response_cache_deploy_targets t WHERE t.app_id = p.app_id AND t.deployment_id = p.target_deployment_id
        AND t.updated_at = p.deploy_plan_updated_at
  )) FOR UPDATE OF u;

-- name: GetCachePublicationUndoReceipt :one
SELECT * FROM response_cache_publications WHERE undo_of = sqlc.arg(publication_id)::uuid;

-- name: RestoreCachePublication :one
INSERT INTO response_cache_publications (
    app_id, rule_id, rule_updated_at, host, request_path, baseline_revision, additional_routes,
    expected_release_id, state, revision, payload, fresh_until, retain_until, published_at, undo_of, restored_from
)
SELECT p.app_id, p.rule_id, p.rule_updated_at, p.host, p.request_path, p.revision, p.additional_routes,
    sqlc.arg(expected_release_id), 'publishing', sqlc.arg(revision), sqlc.arg(payload),
    sqlc.arg(fresh_until), sqlc.arg(retain_until), now(), p.id, sqlc.arg(source_id)
FROM response_cache_publications p WHERE p.id = sqlc.arg(publication_id)::uuid
RETURNING *;

-- name: DeleteCachePublicationUndo :exec
DELETE FROM response_cache_publication_undo WHERE publication_id = sqlc.arg(publication_id)::uuid;

-- name: PruneCachePublicationUndo :exec
DELETE FROM response_cache_publication_undo u USING response_cache_publications p, response_cache_publications s
WHERE p.id = u.publication_id AND s.id = u.source_id AND (
    p.state = 'failed' OR s.published_at <= now() - interval '15 minutes'
    OR (p.state = 'active' AND NOT EXISTS (
        SELECT 1 FROM response_cache_publication_available_undo a WHERE a.publication_id = u.publication_id
    ))
);

-- name: GetCachePublication :one
SELECT * FROM response_cache_publications
WHERE app_id = sqlc.arg(app_id)::uuid AND EXISTS (
    SELECT 1 FROM response_cache_publication_members m
    WHERE m.publication_id = response_cache_publications.id AND m.rule_id = sqlc.arg(rule_id)::uuid
) AND (sqlc.narg(receipt_id)::uuid IS NULL OR id = sqlc.narg(receipt_id)::uuid)
ORDER BY created_at DESC LIMIT 1;

-- name: ClaimCachePublication :one
UPDATE response_cache_publications SET
    state = 'refreshing', reason = '', failed_path = '', observed_release_id = '', lease_until = now() + interval '60 seconds'
WHERE id = (SELECT id FROM response_cache_publications WHERE state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'verified_queued', 'verified_waiting_for_app', 'deploy_queued', 'deploy_waiting_for_app')
    AND created_at >= now() - interval '15 minutes' AND next_attempt_at <= now()
    ORDER BY next_attempt_at LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING *;

-- name: SetCachePublicationOutcome :exec
UPDATE response_cache_publications SET
    state = CASE
        WHEN sqlc.arg(state)::text = 'waiting_for_app' AND target_deployment_id IS NOT NULL THEN 'deploy_waiting_for_app'
        WHEN sqlc.arg(state)::text = 'waiting_for_app' AND expected_release_id <> '' THEN 'verified_waiting_for_app'
        WHEN sqlc.arg(state)::text = 'waiting_for_app' AND additional_routes <> '[]'::jsonb THEN 'group_waiting_for_app'
        ELSE sqlc.arg(state)::text END,
    reason = sqlc.arg(reason), woke_app = sqlc.arg(woke_app),
    failed_path = sqlc.arg(failed_path), observed_release_id = sqlc.arg(observed_release_id), next_attempt_at = now() + interval '10 seconds', lease_until = NULL
WHERE id = sqlc.arg(id)::uuid AND lease_until = sqlc.arg(lease_until)::timestamptz
    AND state = 'refreshing' AND lease_until > now();

-- name: LockCachePublicationLedger :exec
SELECT pg_advisory_xact_lock(711901248673);

-- name: CachePublicationPolicyCurrent :one
SELECT EXISTS (SELECT 1 FROM edge_rules WHERE id = sqlc.arg(rule_id)::uuid AND app_id = sqlc.arg(app_id)::uuid
    AND updated_at = sqlc.arg(rule_updated_at)::timestamptz AND enabled AND mode = 'enforce'
    AND kind = 'cache' AND (expires_at IS NULL OR expires_at > now()))
AND NOT EXISTS (
    SELECT 1 FROM response_cache_purge_change_log c LEFT JOIN response_cache_publications newer ON newer.revision = c.id
    WHERE c.app_id = sqlc.arg(app_id)::uuid AND c.id > sqlc.arg(baseline_revision)::bigint
        AND ((NOT c.is_publication AND newer.id IS NULL) OR (newer.host = sqlc.arg(host)::text AND EXISTS (
            SELECT 1 FROM response_cache_publication_members m
            WHERE m.publication_id = newer.id AND m.request_path = sqlc.arg(request_path)::text
        )))
) AS is_current;

-- name: AllocateCachePublicationRevision :one
INSERT INTO response_cache_purge_change_log (app_id, path_glob, is_publication)
VALUES (sqlc.arg(app_id)::uuid, sqlc.arg(path_glob), true) RETURNING id;

-- name: CompleteCachePublication :execrows
UPDATE response_cache_publications SET state = 'publishing', revision = sqlc.arg(revision)::bigint,
    payload = sqlc.arg(payload)::bytea, fresh_until = sqlc.arg(fresh_until)::timestamptz,
    retain_until = sqlc.arg(retain_until)::timestamptz, woke_app = sqlc.arg(woke_app),
    lease_until = NULL, published_at = now()
WHERE id = sqlc.arg(id)::uuid AND lease_until = sqlc.arg(lease_until)::timestamptz
    AND state = 'refreshing' AND lease_until > now() AND sqlc.arg(fresh_until)::timestamptz > now();

-- name: DropSupersededCachePublicationBodies :exec
UPDATE response_cache_publications p SET payload = NULL
WHERE p.app_id = sqlc.arg(app_id)::uuid AND p.host = sqlc.arg(host)::text
    AND p.revision < sqlc.arg(revision)::bigint AND p.payload IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM response_cache_publication_current_members m WHERE m.publication_id = p.id);

-- name: GetCachePublicationReplay :one
SELECT id, app_id, revision, payload, state, additional_routes FROM response_cache_publications
WHERE revision = sqlc.arg(revision)::bigint;

-- name: ListPendingCachePublications :many
SELECT p.id, p.app_id, p.revision, p.payload, p.state, p.additional_routes
FROM response_cache_publications p
WHERE p.revision > sqlc.arg(after_revision)::bigint AND p.revision <= sqlc.arg(through_revision)::bigint
    AND p.payload IS NOT NULL AND p.retain_until > now()
    AND NOT EXISTS (
        SELECT 1 FROM response_cache_publication_gateways a
        WHERE a.publication_id = p.id AND a.node_name = sqlc.arg(node_name)::text
            AND a.generation = sqlc.arg(generation)::bigint AND a.boot_id = sqlc.arg(boot_id)::uuid
    )
ORDER BY p.revision LIMIT 8;

-- name: AcknowledgeCachePublication :exec
WITH live_node AS MATERIALIZED (
    SELECT n.name FROM compute_nodes n
    WHERE n.name = sqlc.arg(node_name)::text AND n.active AND n.role IN ('compute-only', 'compute-node')
        AND n.gateway_target_url IS NOT NULL AND btrim(n.gateway_target_url) <> ''
    FOR KEY SHARE
), owned AS MATERIALIZED (
    SELECT o.node_name, o.generation, o.boot_id
    FROM gateway_traffic_runtime_observations o JOIN live_node n ON n.name = o.node_name
    WHERE o.generation = sqlc.arg(generation)::bigint AND o.boot_id = sqlc.arg(boot_id)::uuid
    FOR SHARE OF o
)
INSERT INTO response_cache_publication_gateways (publication_id, node_name, boot_id, generation)
SELECT p.id, o.node_name, o.boot_id, o.generation
FROM response_cache_publications p CROSS JOIN owned o
WHERE p.revision = sqlc.arg(revision)::bigint AND p.state IN ('publishing', 'active')
ON CONFLICT (publication_id, node_name) DO UPDATE SET
    boot_id = EXCLUDED.boot_id, generation = EXCLUDED.generation;

-- name: ReadCurrentCachePublication :one
SELECT EXISTS (SELECT 1 FROM response_cache_publications p
    WHERE p.revision = sqlc.arg(revision)::bigint AND p.payload IS NOT NULL AND p.retain_until > now()
    AND p.state IN ('publishing', 'active')
    AND (p.rollback_operation_id IS NULL OR p.state = 'active' OR EXISTS (
        SELECT 1 FROM response_cache_deploy_targets t WHERE t.app_id = p.app_id
            AND t.deployment_id = p.target_deployment_id AND t.updated_at = p.deploy_plan_updated_at
            AND t.activated_at = p.cutover_at
    ))
    AND (p.additional_routes = '[]'::jsonb OR p.state = 'active' OR p.fresh_until > now())
    AND NOT EXISTS (
        SELECT 1 FROM response_cache_publication_members m WHERE m.publication_id = p.id
        AND NOT EXISTS (SELECT 1 FROM response_cache_publication_current_members c
            WHERE c.publication_id = p.id AND c.rule_id = m.rule_id)
    )) AS is_current;

-- name: ListCurrentCachePublicationRoutes :many
SELECT request_path FROM response_cache_publication_current_members WHERE publication_id = sqlc.arg(publication_id)::uuid;

-- name: ClearExpiredCachePublicationBodies :exec
UPDATE response_cache_publications SET payload = NULL WHERE payload IS NOT NULL AND retain_until <= now();

-- name: PruneCachePublicationReceipts :exec
DELETE FROM response_cache_publications p WHERE created_at < now() - interval '2 days'
    AND (revision IS NULL OR NOT EXISTS (SELECT 1 FROM response_cache_purge_change_log c WHERE c.id = p.revision));

-- name: PruneCacheRefreshNotices :exec
DELETE FROM release_approval_events WHERE event LIKE 'cache_refresh_failed:%' AND created_at < now() - interval '2 days';

-- name: ReportCachePublicationSupport :exec
UPDATE gateway_traffic_runtime_observations SET response_cache_publication_boot = boot_id, response_cache_group_publication_boot = boot_id,
    response_cache_prepared_publication_boot = boot_id
WHERE node_name = sqlc.arg(node_name) AND generation = sqlc.arg(generation) AND boot_id = sqlc.arg(boot_id)::uuid
    AND (response_cache_publication_boot IS DISTINCT FROM boot_id OR response_cache_group_publication_boot IS DISTINCT FROM boot_id
        OR response_cache_prepared_publication_boot IS DISTINCT FROM boot_id);

-- name: ReadCachePublicationFleetProgress :one
SELECT coalesce(bool_and(coalesce(
    o.response_cache_publication_boot = o.boot_id AND
    o.reported_at BETWEEN now() - make_interval(secs => sqlc.arg(freshness_seconds)::double precision) AND now(), false)), false)::boolean AS ready,
    coalesce(bool_and(coalesce(
        o.response_cache_group_publication_boot = o.boot_id AND
        o.reported_at BETWEEN now() - make_interval(secs => sqlc.arg(freshness_seconds)::double precision) AND now(), false)), false)::boolean AS group_ready,
    coalesce(bool_and(coalesce(
        o.response_cache_prepared_publication_boot = o.boot_id AND
        o.reported_at BETWEEN now() - make_interval(secs => sqlc.arg(freshness_seconds)::double precision) AND now(), false)), false)::boolean AS prepared_ready
FROM compute_nodes n LEFT JOIN gateway_traffic_runtime_observations o ON o.node_name = n.name
WHERE n.active AND n.role IN ('compute-only', 'compute-node')
    AND n.gateway_target_url IS NOT NULL AND btrim(n.gateway_target_url) <> '';

-- name: ReadCachePublicationGatewayProgress :one
SELECT count(*)::integer AS serving,
    count(a.publication_id)::integer AS applied,
    count(*) FILTER (WHERE o.node_name IS NULL)::integer AS stale
FROM compute_nodes n
LEFT JOIN gateway_traffic_runtime_observations o ON o.node_name = n.name
    AND o.response_cache_publication_boot = o.boot_id
    AND o.reported_at BETWEEN now() - make_interval(secs => sqlc.arg(freshness_seconds)::double precision) AND now()
LEFT JOIN response_cache_publications p ON p.revision = sqlc.arg(revision)::bigint
LEFT JOIN response_cache_publication_gateways a ON a.publication_id = p.id
    AND a.node_name = o.node_name AND a.boot_id = o.boot_id AND a.generation = o.generation
WHERE n.active AND n.role IN ('compute-only', 'compute-node')
    AND n.gateway_target_url IS NOT NULL AND btrim(n.gateway_target_url) <> '';

-- name: ConfirmCachePublications :exec
WITH serving AS MATERIALIZED (
    SELECT n.name, o.boot_id, o.generation, o.response_cache_group_publication_boot, o.response_cache_prepared_publication_boot
    FROM compute_nodes n LEFT JOIN gateway_traffic_runtime_observations o ON o.node_name = n.name
        AND o.response_cache_publication_boot = o.boot_id
        AND o.reported_at BETWEEN now() - make_interval(secs => sqlc.arg(freshness_seconds)::double precision) AND now()
    WHERE n.active AND n.role IN ('compute-only', 'compute-node')
        AND n.gateway_target_url IS NOT NULL AND btrim(n.gateway_target_url) <> ''
)
UPDATE response_cache_publications p SET state = 'active', confirmed_at = now()
WHERE p.state = 'publishing' AND p.fresh_until > now() AND p.payload IS NOT NULL
    AND EXISTS (SELECT 1 FROM serving)
    AND NOT EXISTS (
        SELECT 1 FROM serving g
        WHERE NOT EXISTS (
            SELECT 1 FROM response_cache_publication_gateways a WHERE a.publication_id = p.id
                AND a.node_name = g.name AND a.boot_id = g.boot_id AND a.generation = g.generation
        )
        OR (p.additional_routes <> '[]'::jsonb AND g.response_cache_group_publication_boot IS DISTINCT FROM g.boot_id)
        OR (g.response_cache_prepared_publication_boot IS DISTINCT FROM g.boot_id AND EXISTS (
            SELECT 1 FROM response_cache_preparations prep WHERE prep.publication_id = p.id
        ))
    )
    AND (p.rollback_operation_id IS NULL OR EXISTS (
        SELECT 1 FROM response_cache_deploy_targets t WHERE t.app_id = p.app_id
            AND t.deployment_id = p.target_deployment_id AND t.updated_at = p.deploy_plan_updated_at
            AND t.activated_at = p.cutover_at
    ))
    AND NOT EXISTS (
        SELECT 1 FROM response_cache_publication_members m WHERE m.publication_id = p.id
        AND NOT EXISTS (SELECT 1 FROM response_cache_publication_current_members c
            WHERE c.publication_id = p.id AND c.rule_id = m.rule_id)
    );


-- name: ReadCanaryCachePreparation :one
SELECT prep.* FROM canary_cache_preparations prep
LEFT JOIN response_cache_deploy_plans plan ON plan.app_id = prep.app_id AND plan.updated_at = prep.plan_updated_at
WHERE prep.deployment_id = sqlc.arg(deployment_id)::uuid AND (prep.cutover_at IS NOT NULL OR plan.app_id IS NOT NULL);

-- name: LockCanaryCachePreparation :one
SELECT * FROM canary_cache_preparations WHERE deployment_id = sqlc.arg(deployment_id)::uuid FOR UPDATE;

-- name: QueueCanaryCachePreparation :one
INSERT INTO canary_cache_preparations (deployment_id, app_id, step, plan_updated_at, policy, state, checks_passed_at, prestaged)
VALUES (sqlc.arg(deployment_id)::uuid, sqlc.arg(app_id)::uuid, sqlc.arg(step)::integer,
        sqlc.arg(plan_updated_at)::timestamptz, sqlc.arg(policy)::text, 'queued', sqlc.narg(checks_passed_at)::timestamptz,
        sqlc.arg(prestaged)::boolean)
ON CONFLICT (deployment_id) DO UPDATE
SET step = excluded.step, plan_updated_at = excluded.plan_updated_at, policy = excluded.policy,
    state = 'queued', attempt_id = NULL, lease_until = NULL, stage_id = NULL, fresh_until = NULL,
    requested_at = CASE WHEN canary_cache_preparations.step = excluded.step
        THEN canary_cache_preparations.requested_at ELSE excluded.requested_at END,
    ready_at = NULL, cutover_at = NULL, detail = '',
    held_at = CASE WHEN canary_cache_preparations.step = excluded.step
        AND canary_cache_preparations.plan_updated_at = excluded.plan_updated_at THEN canary_cache_preparations.held_at END,
    recovery_action = '', recovery_at = NULL, recovery_actor = '', prestaged = excluded.prestaged,
    checks_passed_at = CASE WHEN canary_cache_preparations.step = excluded.step
        AND canary_cache_preparations.plan_updated_at = excluded.plan_updated_at
        THEN coalesce(canary_cache_preparations.checks_passed_at, excluded.checks_passed_at) ELSE excluded.checks_passed_at END
RETURNING *;

-- name: MarkCanaryCacheChecksPassed :one
UPDATE canary_cache_preparations SET checks_passed_at = sqlc.arg(checks_passed_at)::timestamptz
WHERE deployment_id = sqlc.arg(deployment_id)::uuid RETURNING *;

-- name: RestartInvalidatedCanaryCachePrestage :execrows
UPDATE canary_cache_preparations
SET state = 'queued', prestaged = false, attempt_id = NULL, lease_until = NULL, stage_id = NULL, fresh_until = NULL,
    ready_at = NULL, detail = sqlc.arg(detail)::text,
    checks_passed_at = coalesce(checks_passed_at, sqlc.arg(checks_passed_at)::timestamptz)
WHERE deployment_id = sqlc.arg(deployment_id)::uuid AND state = 'ready'
    AND attempt_id = sqlc.arg(attempt_id)::uuid AND prestaged;

-- name: ChooseCanaryCacheRecovery :one
UPDATE canary_cache_preparations
SET recovery_action = sqlc.arg(action)::text, recovery_at = clock_timestamp(), recovery_actor = sqlc.arg(actor)::text
WHERE deployment_id = sqlc.arg(deployment_id)::uuid
RETURNING *;

-- name: ClaimCanaryCachePreparation :one
WITH next AS (
    SELECT c.deployment_id
    FROM canary_cache_preparations c
    JOIN deployments d ON d.id = c.deployment_id AND d.app_id = c.app_id
    JOIN response_cache_deploy_plans p ON p.app_id = c.app_id AND p.updated_at = c.plan_updated_at
    WHERE (c.state = 'queued' OR c.state = 'preparing' AND c.lease_until <= clock_timestamp())
      AND p.canary_preparation_policy = c.policy
      AND d.status = 'live' AND d.deleted_at IS NULL AND d.rollout_state IN ('pending', 'rolling_out')
      AND d.canary_step = c.step AND c.step = d.canary_total_steps - 2
      AND d.traffic_percent BETWEEN 1 AND 99
    ORDER BY (c.checks_passed_at IS NULL), c.requested_at, c.deployment_id
    LIMIT 1 FOR UPDATE OF c SKIP LOCKED
)
UPDATE canary_cache_preparations c
SET state = 'preparing', attempt_id = sqlc.arg(attempt_id)::uuid, lease_until = clock_timestamp() + interval '40 seconds'
FROM next WHERE c.deployment_id = next.deployment_id RETURNING c.*;

-- name: CanaryCachePreparationBaseline :one
SELECT coalesce((SELECT max(l.id) FROM response_cache_purge_change_log l WHERE l.app_id = c.app_id), 0)::bigint AS baseline_revision
FROM canary_cache_preparations c
JOIN deployments d ON d.id = c.deployment_id AND d.app_id = c.app_id
JOIN response_cache_deploy_plans p ON p.app_id = c.app_id AND p.updated_at = c.plan_updated_at
JOIN apps a ON a.id = c.app_id JOIN accounts ac ON ac.id = a.account_id
WHERE c.deployment_id = sqlc.arg(deployment_id)::uuid AND c.app_id = sqlc.arg(app_id)::uuid
  AND c.plan_updated_at = sqlc.arg(plan_updated_at)::timestamptz AND c.state = 'preparing'
  AND c.attempt_id = sqlc.arg(attempt_id)::uuid AND c.lease_until > clock_timestamp() AND p.canary_preparation_policy = c.policy
  AND a.status <> 'deleted' AND a.visibility <> 'internal' AND ac.plan IN ('hobby', 'pro', 'scale')
  AND d.status = 'live' AND d.deleted_at IS NULL AND d.rollout_state IN ('pending', 'rolling_out')
  AND d.traffic_percent BETWEEN 1 AND 99 AND d.canary_step = sqlc.arg(step)::integer
  AND d.canary_step = c.step AND c.step = d.canary_total_steps - 2
  AND coalesce(nullif(d.scope, ''), 'default') IN ('default', 'production')
FOR UPDATE OF c;

-- name: FinishCanaryCachePreparation :execrows
UPDATE canary_cache_preparations c
SET state = sqlc.arg(result)::text, detail = sqlc.arg(detail)::text, stage_id = sqlc.narg(stage_id)::uuid,
    fresh_until = sqlc.narg(fresh_until)::timestamptz, lease_until = NULL,
    ready_at = CASE WHEN sqlc.arg(result)::text = 'ready' THEN clock_timestamp() END,
    held_at = CASE WHEN sqlc.arg(result)::text = 'failed' AND c.policy = 'hold' AND c.checks_passed_at IS NOT NULL AND NOT c.prestaged
        THEN coalesce(c.held_at, clock_timestamp()) ELSE c.held_at END,
    first_held_at = CASE WHEN sqlc.arg(result)::text = 'failed' AND c.policy = 'hold' AND c.checks_passed_at IS NOT NULL AND NOT c.prestaged
        THEN coalesce(c.first_held_at, clock_timestamp()) ELSE c.first_held_at END
WHERE c.deployment_id = sqlc.arg(deployment_id)::uuid AND c.attempt_id = sqlc.arg(attempt_id)::uuid
  AND c.state = 'preparing' AND c.lease_until > clock_timestamp()
  AND EXISTS (SELECT 1 FROM deployments d WHERE d.id = c.deployment_id AND d.status = 'live'
      AND d.rollout_state IN ('pending', 'rolling_out') AND d.canary_step = c.step AND d.traffic_percent BETWEEN 1 AND 99);

-- name: InvalidateReadyCanaryCachePreparation :exec
UPDATE canary_cache_preparations SET state = 'failed', detail = sqlc.arg(detail)::text,
    held_at = CASE WHEN policy = 'hold' AND checks_passed_at IS NOT NULL THEN coalesce(held_at, clock_timestamp()) ELSE held_at END,
    first_held_at = CASE WHEN policy = 'hold' AND checks_passed_at IS NOT NULL THEN coalesce(first_held_at, clock_timestamp()) ELSE first_held_at END
WHERE deployment_id = sqlc.arg(deployment_id)::uuid AND state = 'ready' AND attempt_id = sqlc.arg(attempt_id)::uuid;

-- name: CanaryCacheStageOwned :one
SELECT EXISTS (
    SELECT 1 FROM response_cache_preparations
    WHERE app_id = sqlc.arg(app_id)::uuid AND deployment_id = sqlc.arg(deployment_id)::uuid AND publication_id IS NULL
      AND edge_attempt_id = sqlc.arg(attempt_id)::uuid AND edge_stage_id = sqlc.arg(stage_id)::uuid AND promotion_only
)::boolean AS owned;

-- name: CompleteCanaryCacheCutover :exec
UPDATE canary_cache_preparations SET state = sqlc.arg(result)::text, cutover_at = sqlc.arg(cutover_at)::timestamptz
WHERE deployment_id = sqlc.arg(deployment_id)::uuid;

-- name: ClaimCanaryCachePreflight :one
WITH candidate AS (
    SELECT d.id, d.app_id, d.canary_step, p.updated_at, check_run.attempt_id AS previous_attempt_id
    FROM deployments d
    JOIN response_cache_deploy_plans p ON p.app_id = d.app_id AND p.canary_preparation_policy <> ''
    LEFT JOIN canary_cache_preflights check_run ON check_run.deployment_id = d.id
    WHERE d.status = 'live' AND d.deleted_at IS NULL AND d.traffic_percent BETWEEN 1 AND 99
      AND d.rollout_state IN ('pending', 'rolling_out') AND d.canary_step BETWEEN 0 AND d.canary_total_steps - 2
      AND coalesce(nullif(d.scope, ''), 'default') IN ('default', 'production')
      AND (CASE WHEN sqlc.narg(deployment_id)::uuid IS NULL THEN d.canary_step = 0
                ELSE d.id = sqlc.narg(deployment_id)::uuid AND p.updated_at = sqlc.narg(plan_updated_at)::timestamptz END)
      AND (check_run.lease_until IS NULL OR check_run.lease_until <= clock_timestamp() OR check_run.plan_updated_at <> p.updated_at)
      AND (check_run.deployment_id IS NULL OR check_run.plan_updated_at <> p.updated_at
           OR CASE WHEN sqlc.narg(deployment_id)::uuid IS NOT NULL
                   THEN check_run.started_at <= clock_timestamp() - interval '5 seconds'
                   ELSE check_run.attempts < 3 AND (check_run.retry_at <= clock_timestamp()
                       OR check_run.lease_until <= clock_timestamp()) END)
    ORDER BY check_run.started_at NULLS FIRST, d.canary_step_started_at, d.id
    LIMIT 1 FOR UPDATE OF d SKIP LOCKED
), claimed AS (
    INSERT INTO canary_cache_preflights (deployment_id, plan_updated_at, attempt_id, lease_until)
    SELECT id, updated_at, sqlc.arg(attempt_id)::uuid, clock_timestamp() + interval '30 seconds' FROM candidate
    ON CONFLICT (deployment_id) DO UPDATE SET
        plan_updated_at = excluded.plan_updated_at, attempt_id = excluded.attempt_id, lease_until = excluded.lease_until,
        started_at = clock_timestamp(), retry_at = NULL,
        attempts = CASE WHEN canary_cache_preflights.plan_updated_at = excluded.plan_updated_at THEN canary_cache_preflights.attempts + 1 ELSE 1 END,
        result = CASE WHEN canary_cache_preflights.plan_updated_at = excluded.plan_updated_at THEN canary_cache_preflights.result END
    WHERE canary_cache_preflights.attempt_id = (SELECT previous_attempt_id FROM candidate)
    RETURNING deployment_id, attempt_id, plan_updated_at
)
SELECT c.app_id, c.canary_step, claimed.* FROM claimed JOIN candidate c ON c.id = claimed.deployment_id;

-- name: FinishCanaryCachePreflight :execrows
UPDATE canary_cache_preflights check_run
SET lease_until = NULL, result = coalesce(sqlc.narg(result)::jsonb, check_run.result),
    retry_at = CASE WHEN sqlc.arg(retry)::boolean AND check_run.attempts < 3 THEN clock_timestamp() + interval '10 seconds' END
WHERE check_run.deployment_id = sqlc.arg(deployment_id)::uuid AND check_run.attempt_id = sqlc.arg(attempt_id)::uuid
  AND check_run.lease_until > clock_timestamp()
  AND EXISTS (
    SELECT 1 FROM deployments d JOIN response_cache_deploy_plans p ON p.app_id = d.app_id
    WHERE d.id = check_run.deployment_id AND d.status = 'live' AND d.deleted_at IS NULL
      AND d.rollout_state IN ('pending', 'rolling_out') AND d.traffic_percent BETWEEN 1 AND 99
      AND d.canary_step = sqlc.arg(step)::integer AND d.canary_step BETWEEN 0 AND d.canary_total_steps - 2
      AND p.updated_at = check_run.plan_updated_at AND p.canary_preparation_policy <> ''
  );

-- name: ReadCanaryCachePreflight :one
SELECT check_run.result FROM canary_cache_preflights check_run
JOIN deployments d ON d.id = check_run.deployment_id
JOIN response_cache_deploy_plans p ON p.app_id = d.app_id AND p.updated_at = check_run.plan_updated_at
WHERE d.id = sqlc.arg(deployment_id)::uuid AND check_run.result IS NOT NULL AND p.canary_preparation_policy <> '';

-- name: CanaryCacheFinalStepStats :one
SELECT count(*)::bigint AS "total", count(*) FILTER (WHERE first_held_at IS NOT NULL)::bigint AS held
FROM canary_cache_preparations WHERE checks_passed_at >= now() - interval '7 days';


-- name: ListCanaryCachePrestageCandidates :many
SELECT d.id, d.app_id, d.canary_step, d.canary_total_steps, d.canary_step_started_at,
    d.canary_preset, d.canary_stages, p.updated_at AS plan_updated_at
FROM deployments d
JOIN response_cache_deploy_plans p ON p.app_id = d.app_id AND p.canary_preparation_policy <> ''
WHERE d.status = 'live' AND d.deleted_at IS NULL AND d.traffic_percent BETWEEN 1 AND 99
    AND d.rollout_state IN ('pending', 'rolling_out') AND d.canary_total_steps >= 2
    AND d.canary_step = d.canary_total_steps - 2 AND d.canary_step_started_at IS NOT NULL
    AND coalesce(nullif(d.scope, ''), 'default') IN ('default', 'production')
    AND d.id > sqlc.arg(after_deployment_id)::uuid
    AND NOT EXISTS (SELECT 1 FROM canary_cache_preparations c WHERE c.deployment_id = d.id
        AND (c.cutover_at IS NOT NULL OR c.step = d.canary_step AND c.plan_updated_at = p.updated_at))
ORDER BY d.id LIMIT sqlc.arg(max_rows)::integer;

-- name: LockCanaryCachePrestageCandidate :one
SELECT p.canary_preparation_policy FROM deployments d
JOIN response_cache_deploy_plans p ON p.app_id = d.app_id AND p.canary_preparation_policy <> ''
WHERE d.id = sqlc.arg(deployment_id)::uuid AND d.app_id = sqlc.arg(app_id)::uuid AND d.status = 'live' AND d.deleted_at IS NULL
    AND d.rollout_state IN ('pending', 'rolling_out') AND d.traffic_percent BETWEEN 1 AND 99
    AND d.canary_step = sqlc.arg(step)::integer AND d.canary_step = d.canary_total_steps - 2
    AND d.canary_step_started_at = sqlc.arg(step_started_at)::timestamptz
    AND coalesce(nullif(d.scope, ''), 'default') IN ('default', 'production')
    AND p.updated_at = sqlc.arg(plan_updated_at)::timestamptz
    AND NOT EXISTS (SELECT 1 FROM canary_cache_preparations c WHERE c.deployment_id = d.id
        AND (c.cutover_at IS NOT NULL OR c.step = d.canary_step AND c.plan_updated_at = p.updated_at))
FOR UPDATE OF d;

-- name: NextRollbackCacheTarget :one
SELECT r.app_id, r.deployment_id, r.updated_at, r.activated_at::timestamptz AS cutover_at, r.rollback_operation_id
FROM response_cache_rollback_targets r JOIN response_cache_deploy_plans plan ON plan.app_id = r.app_id
WHERE r.activated_at > now() - interval '15 minutes'
  AND (sqlc.arg(group_ready)::boolean OR jsonb_array_length(plan.routes) = 1)
  AND NOT EXISTS (SELECT 1 FROM response_cache_publications p WHERE p.rollback_operation_id = r.rollback_operation_id)
ORDER BY r.activated_at, r.app_id LIMIT 1;

-- name: RollbackCacheSnapshot :one
WITH source AS MATERIALIZED (
    SELECT s.* FROM response_cache_publications s
    WHERE s.app_id = sqlc.arg(app_id)::uuid AND s.target_deployment_id = sqlc.arg(deployment_id)::uuid
      AND s.cutover_at < sqlc.arg(cutover_at)::timestamptz AND s.state = 'active' AND s.confirmed_at IS NOT NULL
    ORDER BY s.revision DESC LIMIT 1
)
SELECT src.id, src.fresh_until, coalesce(src.payload, saved.payload)::bytea AS payload
FROM source src JOIN response_cache_deploy_plans plan ON plan.app_id = src.app_id
LEFT JOIN LATERAL (
    SELECT u.payload FROM response_cache_publication_undo u
    JOIN response_cache_publications replaced ON replaced.id = u.publication_id
    WHERE u.source_id = src.id AND replaced.target_deployment_id IS NOT NULL
      AND replaced.deploy_plan_updated_at = plan.updated_at AND replaced.host = plan.host
    ORDER BY replaced.created_at DESC LIMIT 1
) saved ON true
WHERE plan.retain_previous AND src.deploy_plan_updated_at = plan.updated_at AND src.host = plan.host
    AND src.fresh_until > clock_timestamp() AND src.published_at > now() - interval '15 minutes'
    AND coalesce(src.payload, saved.payload) IS NOT NULL
    AND (SELECT count(*) FROM response_cache_publication_members m WHERE m.publication_id = src.id) = jsonb_array_length(plan.routes)
    AND NOT EXISTS (
        SELECT 1 FROM jsonb_to_recordset(plan.routes) AS route(rule_id uuid, path text, rule_updated_at timestamptz)
        WHERE NOT EXISTS (
            SELECT 1 FROM response_cache_publication_members m JOIN edge_rules r ON r.id = m.rule_id AND r.app_id = src.app_id
            WHERE m.publication_id = src.id AND m.rule_id = route.rule_id AND m.request_path = route.path
              AND m.rule_updated_at = route.rule_updated_at AND r.updated_at = m.rule_updated_at
              AND r.enabled AND r.mode = 'enforce' AND r.kind = 'cache' AND (r.expires_at IS NULL OR r.expires_at > clock_timestamp())
        )
    )
    AND NOT EXISTS (
        SELECT 1 FROM response_cache_purge_change_log c
        LEFT JOIN response_cache_publications newer ON newer.revision = c.id
        WHERE c.app_id = src.app_id AND c.id > src.revision
          AND ((NOT c.is_publication AND newer.id IS NULL) OR (newer.target_deployment_id IS NULL AND newer.host = src.host AND EXISTS (
              SELECT 1 FROM response_cache_publication_members m JOIN response_cache_publication_members n
                ON m.request_path = n.request_path
              WHERE m.publication_id = src.id AND n.publication_id = newer.id
          )))
    );

-- name: ActivateRollbackCacheSnapshot :execrows
UPDATE response_cache_publications
SET state = 'publishing', revision = sqlc.arg(revision)::bigint, payload = sqlc.arg(payload)::bytea,
    restored_from = sqlc.arg(source_id)::uuid, fresh_until = sqlc.arg(fresh_until)::timestamptz,
    retain_until = sqlc.arg(fresh_until)::timestamptz, published_at = clock_timestamp()
WHERE id = sqlc.arg(id)::uuid AND state = 'deploy_queued' AND rollback_operation_id IS NOT NULL
    AND sqlc.arg(fresh_until)::timestamptz > clock_timestamp() AND EXISTS (
        SELECT 1 FROM response_cache_deploy_targets t WHERE t.app_id = response_cache_publications.app_id
            AND t.deployment_id = target_deployment_id AND t.updated_at = deploy_plan_updated_at AND t.activated_at = cutover_at
    );

-- name: RequeueExpiredRollbackCacheSnapshots :exec
WITH retryable AS MATERIALIZED (
    SELECT p.id, p.revision FROM response_cache_publications p
    WHERE p.state = 'publishing' AND p.restored_from IS NOT NULL AND p.rollback_operation_id IS NOT NULL
        AND (p.fresh_until <= clock_timestamp() OR EXISTS (
            SELECT 1 FROM response_cache_publication_members m WHERE m.publication_id = p.id
            AND NOT EXISTS (SELECT 1 FROM response_cache_publication_current_members c
                WHERE c.publication_id = p.id AND c.rule_id = m.rule_id)
        ))
        AND p.created_at > now() - interval '15 minutes'
        AND NOT EXISTS (
            SELECT 1 FROM response_cache_publications other
            JOIN response_cache_publication_members n ON n.publication_id = other.id
            JOIN response_cache_publication_members m ON m.publication_id = p.id
              AND (n.rule_id = m.rule_id OR (other.host = p.host AND n.request_path = m.request_path))
            WHERE other.app_id = p.app_id AND other.state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app',
                'verified_queued', 'verified_waiting_for_app', 'deploy_queued', 'deploy_waiting_for_app', 'refreshing')
        ) AND EXISTS (
            SELECT 1 FROM response_cache_rollback_targets t WHERE t.rollback_operation_id = p.rollback_operation_id
                AND t.app_id = p.app_id AND t.updated_at = p.deploy_plan_updated_at AND t.activated_at = p.cutover_at
        )
    FOR UPDATE OF p
), marked AS (
    -- Preserve the type of legacy revisions before clearing their receipt link.
    UPDATE response_cache_purge_change_log c SET is_publication = true
    FROM retryable r WHERE c.id = r.revision AND NOT c.is_publication
)
UPDATE response_cache_publications p SET state = 'deploy_queued', restored_from = NULL, revision = NULL,
    payload = NULL, fresh_until = NULL, retain_until = NULL, published_at = NULL, next_attempt_at = clock_timestamp(),
    baseline_revision = coalesce((SELECT max(c.id) FROM response_cache_purge_change_log c WHERE c.app_id = p.app_id), 0)
FROM retryable r WHERE p.id = r.id;

-- name: GetRollbackCachePublication :one
SELECT * FROM response_cache_publications
WHERE app_id = sqlc.arg(app_id)::uuid AND rollback_operation_id = sqlc.arg(rollback_operation_id)::uuid
ORDER BY created_at DESC, id DESC LIMIT 1;

-- name: RollbackCachePlanApplies :one
SELECT EXISTS (SELECT 1 FROM response_cache_rollback_targets
    WHERE app_id = sqlc.arg(app_id)::uuid AND rollback_operation_id = sqlc.arg(rollback_operation_id)::uuid
      AND activated_at > now() - interval '15 minutes')::boolean AS applies;

-- name: RollbackCacheOutcomes :one
WITH latest AS (
    SELECT DISTINCT ON (rollback_operation_id) state, restored_from
    FROM response_cache_publications
    WHERE rollback_operation_id IS NOT NULL AND created_at > now() - interval '2 days'
    ORDER BY rollback_operation_id, created_at DESC, id DESC
)
SELECT count(*) FILTER (WHERE state = 'active' AND restored_from IS NOT NULL)::bigint AS restored,
       count(*) FILTER (WHERE state = 'active' AND restored_from IS NULL)::bigint AS refreshed,
       count(*) FILTER (WHERE state = 'failed')::bigint AS failed
FROM latest;


-- name: ClaimCacheWakeRefill :one
WITH serving AS MATERIALIZED (
    SELECT p.*, i.id AS instance_id, i.wake_id
    FROM response_cache_deploy_targets t JOIN response_cache_deploy_plans p ON p.app_id = t.app_id
    JOIN instances i ON i.app_id = t.app_id AND i.deployment_id = t.deployment_id
    WHERE t.app_id = sqlc.arg(app_id)::uuid AND t.deployment_id = sqlc.arg(deployment_id)::uuid
      AND i.id = sqlc.arg(instance_id)::uuid AND i.wake_id = sqlc.arg(wake_id)::uuid
      AND i.state = 'running' AND i.mode = 'normal' AND i.kind = 'wake' AND p.refill_after_wake
    FOR SHARE OF i
), claim AS (
    INSERT INTO response_cache_wake_refills (instance_id, wake_id)
    SELECT instance_id, wake_id FROM serving
    ON CONFLICT (instance_id) DO UPDATE SET wake_id = EXCLUDED.wake_id
    WHERE response_cache_wake_refills.wake_id <> EXCLUDED.wake_id
    RETURNING instance_id
), demand AS (
    INSERT INTO response_cache_wake_refill_observations (rule_id, wake_id, outcome)
    SELECT r.id, serving.wake_id, 'demand'
    FROM serving JOIN claim USING (instance_id)
    JOIN edge_rules r ON r.id = sqlc.narg(request_rule_id)::uuid AND r.app_id = serving.app_id
    WHERE serving.host = sqlc.arg(request_host)::text AND EXISTS (
        SELECT 1 FROM jsonb_to_recordset(serving.routes) AS route(rule_id uuid)
        WHERE route.rule_id = r.id
    )
    ON CONFLICT DO NOTHING
)
SELECT p.* FROM response_cache_deploy_plans p
JOIN serving ON serving.app_id = p.app_id JOIN claim ON claim.instance_id = serving.instance_id;

-- name: CacheWakeRefillCurrent :one
SELECT coalesce((SELECT max(id) FROM response_cache_purge_change_log
    WHERE app_id = sqlc.arg(app_id)::uuid), 0)::bigint AS revision, EXISTS (
    SELECT 1 FROM response_cache_deploy_targets t
    JOIN response_cache_deploy_plans p ON p.app_id = t.app_id AND p.updated_at = t.updated_at
    JOIN instances i ON i.app_id = t.app_id AND i.deployment_id = t.deployment_id
    JOIN edge_rules r ON r.app_id = t.app_id AND r.id = sqlc.arg(rule_id)::uuid
    WHERE t.app_id = sqlc.arg(app_id)::uuid AND t.deployment_id = sqlc.arg(deployment_id)::uuid
      AND t.updated_at = sqlc.arg(plan_updated_at)::timestamptz AND p.refill_after_wake
      AND NOT coalesce((p.wake_refill_controls->(r.id::text)->>'paused')::boolean, false)
      AND i.id = sqlc.arg(instance_id)::uuid AND i.wake_id = sqlc.arg(wake_id)::uuid
      AND i.state = 'running' AND i.mode = 'normal' AND i.kind = 'wake'
      AND r.updated_at = sqlc.arg(rule_updated_at)::timestamptz AND r.enabled AND r.mode = 'enforce'
      AND r.kind = 'cache' AND (r.expires_at IS NULL OR r.expires_at > clock_timestamp())
      AND NOT EXISTS (
          SELECT 1 FROM response_cache_publication_current_members m
          JOIN response_cache_publications c ON c.id = m.publication_id AND c.app_id = t.app_id
          WHERE m.rule_id = r.id AND c.host = p.host AND (c.target_deployment_id IS NULL OR c.target_deployment_id = t.deployment_id)
      )
)::boolean AS current;


-- name: ListCacheWakeRefillDemand :many
SELECT o.rule_id, count(*)::bigint AS wakes FROM response_cache_wake_refill_observations o
JOIN edge_rules r ON r.id = o.rule_id AND r.app_id = sqlc.arg(app_id)::uuid
JOIN response_cache_deploy_plans p ON p.app_id = r.app_id AND p.refill_after_wake
WHERE o.outcome = 'demand' AND o.rule_id = ANY(sqlc.arg(rule_ids)::uuid[])
  AND o.observed_at >= greatest(now() - interval '24 hours', p.updated_at)
GROUP BY o.rule_id;

-- name: RecordCacheWakeRefillUse :execrows
INSERT INTO response_cache_wake_refill_observations (rule_id, wake_id, outcome, observed_at)
SELECT r.id, sqlc.arg(wake_id)::uuid, 'used', sqlc.arg(served_at)::timestamptz FROM edge_rules r
WHERE r.id = sqlc.arg(rule_id)::uuid AND r.app_id = sqlc.arg(app_id)::uuid
ON CONFLICT DO NOTHING;

-- name: SetCacheWakeRefillPause :one
UPDATE response_cache_deploy_plans p SET wake_refill_controls = CASE
    WHEN coalesce((p.wake_refill_controls->(sqlc.arg(rule_id)::uuid::text)->>'paused')::boolean, false) = sqlc.arg(paused)::boolean
    THEN p.wake_refill_controls
    ELSE jsonb_set(p.wake_refill_controls, ARRAY[sqlc.arg(rule_id)::uuid::text], jsonb_build_object(
        'paused', sqlc.arg(paused)::boolean,
        'changed_at', clock_timestamp(),
        'enabled_since', CASE WHEN sqlc.arg(paused)::boolean THEN p.wake_refill_controls->(sqlc.arg(rule_id)::uuid::text)->'changed_at' END
    ))
END
WHERE p.app_id = sqlc.arg(app_id)::uuid AND p.refill_after_wake
  AND EXISTS (SELECT 1 FROM jsonb_to_recordset(p.routes) AS route(rule_id uuid)
      WHERE route.rule_id = sqlc.arg(rule_id)::uuid)
RETURNING *;

-- name: RecordCacheWakeRefillCompletion :exec
INSERT INTO response_cache_wake_refill_observations (rule_id, wake_id, outcome, observed_at, fresh_until)
SELECT r.id, sqlc.arg(wake_id)::uuid, 'refilled', sqlc.arg(stored_at)::timestamptz, sqlc.arg(fresh_until)::timestamptz
FROM edge_rules r WHERE r.id = sqlc.arg(rule_id)::uuid AND r.app_id = sqlc.arg(app_id)::uuid
ON CONFLICT DO NOTHING;

-- name: ListCacheWakeRefillEvidence :many
SELECT o.rule_id, count(*)::bigint AS completed, count(hit.wake_id)::bigint AS used
FROM response_cache_deploy_plans p
JOIN jsonb_to_recordset(p.routes) AS route(rule_id uuid, rule_updated_at timestamptz) ON true
JOIN edge_rules r ON r.id = route.rule_id AND r.app_id = p.app_id AND r.updated_at = route.rule_updated_at
    AND r.enabled AND r.mode = 'enforce' AND r.kind = 'cache' AND (r.expires_at IS NULL OR r.expires_at > now())
JOIN response_cache_wake_refill_observations o ON o.rule_id = route.rule_id AND o.outcome = 'refilled'
LEFT JOIN response_cache_wake_refill_observations hit ON hit.rule_id = o.rule_id AND hit.wake_id = o.wake_id
    AND hit.outcome = 'used' AND hit.observed_at >= o.observed_at AND hit.observed_at < o.fresh_until
WHERE p.app_id = sqlc.arg(app_id)::uuid AND p.refill_after_wake
    AND o.observed_at >= greatest(p.updated_at, p.wake_refill_enabled_at, now() - interval '7 days')
    AND o.fresh_until <= now() - interval '2 seconds'
GROUP BY o.rule_id;

-- name: PruneCacheWakeRefillObservations :exec
DELETE FROM response_cache_wake_refill_observations
WHERE observed_at < now() - interval '8 days'
   OR (outcome = 'demand' AND observed_at < now() - interval '25 hours');
