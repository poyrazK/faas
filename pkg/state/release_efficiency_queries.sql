-- name: ReadReleaseEfficiencyTarget :one
SELECT d.status, d.scope, d.traffic_percent, d.rollout_state, d.canary_total_steps,
       d.rollout_started_at, d.rollout_completed_at,
       EXISTS (
           SELECT 1 FROM deployments sibling
           WHERE sibling.app_id = a.id AND sibling.id <> d.id
             AND sibling.deleted_at IS NULL AND sibling.status = 'live'
             AND sibling.traffic_percent > 0 AND sibling.scope IN ('', 'default', 'production')
       ) AS split,
       EXISTS (
           SELECT 1 FROM deployments prior
           WHERE prior.app_id = a.id AND prior.id <> d.id
             AND prior.scope IN ('', 'default', 'production')
             AND prior.rollout_state = 'complete'
             AND prior.rollout_completed_at <= COALESCE(d.rollout_started_at, d.rollout_completed_at)
       ) AS has_predecessor,
       (EXISTS (
           SELECT 1 FROM deployment_rollbacks r
           WHERE r.app_id = a.id AND r.account_id = a.account_id AND r.target_deployment_id = d.id
             AND r.status = 'complete' AND r.finished_at = d.rollout_completed_at
       ) OR EXISTS (
           SELECT 1 FROM deployment_rollback_operations r
           WHERE r.app_id = a.id AND r.account_id = a.account_id AND r.target_deployment_id = d.id
             AND r.status = 'complete'
             AND r.updated_at BETWEEN d.rollout_completed_at AND d.rollout_completed_at + interval '2 minutes'
             AND NULLIF(r.receipt->>'completed_at', '')::timestamptz
                 BETWEEN d.rollout_completed_at - interval '5 seconds' AND d.rollout_completed_at + interval '5 seconds'
       )) AS rollback_activation
FROM apps a JOIN deployments d ON d.app_id = a.id
WHERE a.account_id = sqlc.arg(account_id)::uuid AND a.id = sqlc.arg(app_id)::uuid
  AND d.id = sqlc.arg(deployment_id)::uuid AND d.deleted_at IS NULL;

-- name: ReadReleaseEfficiencyTraffic :one
-- Limit retained rows, then weight the aggregated rows by their request count.
WITH sample AS MATERIALIZED (
    SELECT t.deployment_id, t.status, t.latency_ms, t.count,
           t.execution_path, t.execution_wake_id,
           request_analytics_method(t.method) || ' ' ||
           CASE WHEN starts_with(t.route, t.method || ' /') THEN substr(t.route, length(t.method) + 2)
                ELSE t.route END AS route_key
    FROM request_telemetry t
    LEFT JOIN deployments d ON d.app_id = t.app_id AND d.id = t.deployment_id
    WHERE t.app_id = sqlc.arg(app_id)::uuid AND t.account_id = sqlc.arg(account_id)::uuid
      AND t.received_at >= sqlc.arg(window_from)::timestamptz AND t.received_at < sqlc.arg(window_until)::timestamptz
      AND t.deployment_id <> '00000000-0000-0000-0000-000000000000'::uuid
      AND (sqlc.arg(include_nonproduction)::bool OR COALESCE(d.scope, '') IN ('', 'default', 'production'))
      AND NOT t.platform_refusal AND NOT t.deployment_pinned AND NOT t.long_lived
    LIMIT 50001
), totals AS (
    SELECT count(*) > 50000 AS truncated,
           count(DISTINCT deployment_id)::bigint AS deployments,
           COALESCE(min(deployment_id::text), '')::text AS deployment_id,
           COALESCE(sum(count), 0)::bigint AS requests,
           COALESCE(sum(count) FILTER (WHERE status BETWEEN 200 AND 299), 0)::bigint AS successes,
           COALESCE(sum(count) FILTER (WHERE status BETWEEN 500 AND 599), 0)::bigint AS server_errors,
           count(DISTINCT execution_wake_id) FILTER (
               WHERE execution_path IN ('fresh_boot', 'snapshot_restore') AND execution_wake_id <> ''
           )::bigint AS wakes,
           COALESCE(bool_and(execution_path = 'warm'
               OR (execution_path IN ('fresh_boot', 'snapshot_restore') AND execution_wake_id <> '')), false)::bool AS wake_coverage
    FROM sample
), latency_counts AS (
    SELECT latency_ms, sum(count)::bigint AS requests
    FROM sample WHERE NOT (SELECT truncated FROM totals)
    GROUP BY latency_ms
), ranked AS (
    SELECT latency_ms, sum(requests) OVER (ORDER BY latency_ms) AS cumulative, sum(requests) OVER () AS total
    FROM latency_counts
), routes AS (
    SELECT route_key, sum(count)::bigint AS requests
    FROM sample WHERE NOT (SELECT truncated FROM totals)
    GROUP BY route_key LIMIT 101
)
SELECT totals.*,
       COALESCE((SELECT min(latency_ms) FROM ranked WHERE cumulative >= total * 0.95), 0)::int AS p95_ms,
       (SELECT count(*) > 100 FROM routes)::bool AS too_many_routes,
       COALESCE((SELECT jsonb_object_agg(route_key, requests) FROM routes), '{}'::jsonb)::jsonb AS route_counts
FROM totals;

-- name: ReadReleaseEfficiencyCompute :one
-- Ownership comes from the app-scoped instance link. Check coverage
-- independently: a missing usage row in an uncovered minute is not zero.
SELECT
    COALESCE(sum(u.mb_seconds) FILTER (WHERE i.deployment_id = sqlc.arg(deployment_id)::uuid), 0)::bigint AS mb_seconds,
    COALESCE(bool_or(i.id IS NULL AND u.mb_seconds > 0), false)::bool AS unattributed,
    (SELECT count(*) FROM financial_sampling_windows
     WHERE minute >= sqlc.arg(window_from)::timestamptz AND minute < sqlc.arg(window_until)::timestamptz
       AND compute_complete)::bigint AS covered_minutes,
    EXISTS (
        SELECT 1 FROM invocations v
        WHERE v.app_id = sqlc.arg(app_id)::uuid AND v.account_id = sqlc.arg(account_id)::uuid
          AND v.received_at < sqlc.arg(window_until)::timestamptz
          AND (v.completed_at > sqlc.arg(window_from)::timestamptz OR v.completed_at IS NULL)
    ) AS background_work
FROM usage_minutes u
LEFT JOIN instances i ON i.id = u.instance_id AND i.app_id = u.app_id
WHERE u.app_id = sqlc.arg(app_id)::uuid AND u.account_id = sqlc.arg(account_id)::uuid
  AND u.meter_kind = 'app'
  AND u.minute >= sqlc.arg(window_from)::timestamptz AND u.minute < sqlc.arg(window_until)::timestamptz;

-- name: ReleaseEfficiencyBaselineServed :one
SELECT EXISTS (
    SELECT 1 FROM deployments
    WHERE id = sqlc.arg(deployment_id)::uuid AND app_id = sqlc.arg(app_id)::uuid
      AND scope IN ('', 'default', 'production') AND rollout_state = 'complete'
      AND rollout_completed_at <= sqlc.arg(window_from)::timestamptz
)::bool AS confirmed;

-- name: ReadScenarioEfficiencyApp :one
-- The run owns the live developer session, and the deployment existed before
-- sampling began. A production app cannot be selected by these identifiers.
SELECT a.id FROM scenario_test_members m
JOIN apps a ON a.id = m.app_id AND a.account_id = m.account_id
JOIN deployments d ON d.app_id = a.id AND d.id = sqlc.arg(deployment_id)::uuid
WHERE m.account_id = sqlc.arg(account_id)::uuid AND m.run_id = sqlc.arg(run_id)::text
  AND m.workload_name = sqlc.arg(workload)::text
  AND a.preview_of_slug <> '' AND a.preview_pr_number = 0 AND a.preview_pr_state = 'open'
  AND a.status <> 'deleted' AND a.preview_expires_at > greatest(sqlc.arg(window_until)::timestamptz, now())
  AND a.created_at <= sqlc.arg(window_from)::timestamptz AND d.created_at <= sqlc.arg(window_from)::timestamptz
  AND d.deleted_at IS NULL AND d.status = 'live';
