-- name: ReadRouteMonitorRegressionShadow :one
SELECT regression_shadow FROM route_monitors
WHERE account_id = sqlc.arg(account_id)::text::uuid AND app_id = sqlc.arg(app_id)::text::uuid;

-- name: LockRouteMonitorRegressionShadow :one
SELECT regression_shadow FROM route_monitors
WHERE account_id = sqlc.arg(account_id)::text::uuid AND app_id = sqlc.arg(app_id)::text::uuid
  AND enabled AND revision = sqlc.arg(revision)::bigint
  AND last_deployment_id = sqlc.arg(deployment_id)::text::uuid
FOR UPDATE SKIP LOCKED;

-- name: WriteRouteMonitorRegressionShadow :exec
UPDATE route_monitors SET regression_shadow = sqlc.arg(shadow)::jsonb
WHERE account_id = sqlc.arg(account_id)::text::uuid AND app_id = sqlc.arg(app_id)::text::uuid;

-- name: RouteMonitorRegressionObservations :many
-- The route join preserves the exact normalized method and path of the
-- production route monitor. Probe with one extra row to reject a partial read.
WITH routes AS (
    SELECT (value->>'method')::text AS method, (value->>'path')::text AS path,
           (value->>'budget_ms')::integer AS budget_ms,
           (value->>'ambiguous_upper')::integer AS ambiguous_upper
    FROM jsonb_array_elements(sqlc.arg(routes)::jsonb)
), sampled AS MATERIALIZED (
    SELECT r.method, r.path, t.count,
           t.received_at >= sqlc.arg(current_from)::timestamptz AS is_current,
           t.latency_ms > r.budget_ms AS breach,
           t.latency_ms > r.budget_ms AND t.latency_ms <> r.ambiguous_upper AS definite
    FROM request_telemetry t JOIN routes r ON t.method = r.method AND t.route = r.method || ' ' || r.path
    WHERE t.app_id = sqlc.arg(app_id)::text::uuid AND t.account_id = sqlc.arg(account_id)::text::uuid
      AND t.deployment_id = sqlc.arg(deployment_id)::text::uuid
      AND t.received_at >= sqlc.arg(baseline_from)::timestamptz AND t.received_at < sqlc.arg(window_until)::timestamptz
      AND NOT t.platform_refusal AND NOT t.deployment_pinned AND NOT t.long_lived
    LIMIT 50001
), limit_check AS (
    SELECT count(*) > 50000 AS truncated FROM sampled
), counts AS (
    SELECT method, path,
           SUM(count) FILTER (WHERE is_current)::bigint AS current_requests,
           SUM(count) FILTER (WHERE is_current AND definite)::bigint AS current_min,
           SUM(count) FILTER (WHERE is_current AND breach)::bigint AS current_max,
           SUM(count) FILTER (WHERE NOT is_current)::bigint AS baseline_requests,
           SUM(count) FILTER (WHERE NOT is_current AND definite)::bigint AS baseline_min,
           SUM(count) FILTER (WHERE NOT is_current AND breach)::bigint AS baseline_max
    FROM sampled WHERE NOT (SELECT truncated FROM limit_check)
    GROUP BY method, path
)
SELECT r.method::text, r.path::text, limit_check.truncated,
       COALESCE(counts.current_requests, 0)::bigint AS current_requests,
       COALESCE(counts.current_min, 0)::bigint AS current_min,
       COALESCE(counts.current_max, 0)::bigint AS current_max,
       COALESCE(counts.baseline_requests, 0)::bigint AS baseline_requests,
       COALESCE(counts.baseline_min, 0)::bigint AS baseline_min,
       COALESCE(counts.baseline_max, 0)::bigint AS baseline_max
FROM routes r CROSS JOIN limit_check LEFT JOIN counts USING (method, path)
ORDER BY r.method, r.path;

-- name: ListWorkspaceRouteRegressions :many
WITH scope AS (
    SELECT unnest(sqlc.arg(app_ids)::uuid[]) AS app_id, unnest(sqlc.arg(account_ids)::uuid[]) AS account_id
)
SELECT m.app_id::text AS app_id, COALESCE(m.last_deployment_id::text, '')::text AS deployment_id,
       finding.incident::jsonb AS incident
FROM scope s JOIN route_monitors m ON m.app_id = s.app_id AND m.account_id = s.account_id
CROSS JOIN LATERAL jsonb_array_elements(COALESCE(m.regression_shadow->'incidents', '[]'::jsonb)) AS finding(incident)
WHERE m.enabled
  AND m.regression_shadow->>'revision' = m.revision::text
  AND m.regression_shadow->>'deployment_id' = m.last_deployment_id::text
  AND finding.incident->>'status' = 'open'
  AND (finding.incident->'current'->>'until')::timestamptz >= sqlc.arg(since)::timestamptz
ORDER BY (finding.incident->>'excess_min')::double precision DESC, m.app_id, finding.incident->>'id'
LIMIT 26;
