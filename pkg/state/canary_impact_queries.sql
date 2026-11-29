-- name: RequestTelemetryCanaryImpact :many
-- Use the indexed app/deployment time bounds. Window scores are suppressed
-- when the capped sample omits eligible rows on either deployment.
WITH selected AS (
    SELECT value->>'method' AS method, value->>'path' AS path,
           (value->>'budget_ms')::int AS budget_ms, (value->>'ambiguous_upper')::int AS ambiguous_upper
    FROM jsonb_array_elements(sqlc.narg(routes)::jsonb)
), sampled AS MATERIALIZED (
    SELECT t.deployment_id, COALESCE(s.method || ' ' || s.path, t.route) AS route,
           t.method, t.latency_ms, t.count, t.received_at,
           COALESCE(s.budget_ms, sqlc.arg(budget_ms)::int) AS budget_ms,
           COALESCE(s.ambiguous_upper, sqlc.arg(ambiguous_upper)::int) AS ambiguous_upper
    FROM request_telemetry t
    LEFT JOIN selected s ON s.method = t.method AND t.route IN (s.path, s.method || ' ' || s.path)
    WHERE t.app_id = sqlc.arg(app_id)::uuid AND t.account_id = sqlc.arg(account_id)::uuid
      AND t.deployment_id IN (sqlc.arg(canary_id)::uuid, sqlc.arg(stable_id)::uuid)
      AND t.received_at >= sqlc.arg(window_from)::timestamptz
      AND t.received_at < sqlc.arg(window_until)::timestamptz
      AND NOT t.platform_refusal AND NOT t.deployment_pinned AND NOT t.long_lived
      AND (NOT sqlc.arg(configured_only)::boolean OR s.path IS NOT NULL)
      AND (left(t.route, 1) = '/' OR left(split_part(t.route, ' ', 2), 1) = '/')
    LIMIT 50001
), sample_limit AS (
    SELECT count(*) > 50000 AS truncated FROM sampled
), minute AS (
    SELECT route, method, date_bin(interval '1 minute', received_at, 'epoch'::timestamptz) AS bucket,
           COALESCE(SUM(count) FILTER (WHERE deployment_id = sqlc.arg(canary_id)::uuid), 0)::bigint AS canary,
           COALESCE(SUM(count) FILTER (WHERE deployment_id = sqlc.arg(stable_id)::uuid), 0)::bigint AS stable,
           COALESCE(SUM(count) FILTER (WHERE deployment_id = sqlc.arg(canary_id)::uuid
               AND latency_ms > budget_ms AND latency_ms <> ambiguous_upper), 0)::bigint AS canary_min,
           COALESCE(SUM(count) FILTER (WHERE deployment_id = sqlc.arg(canary_id)::uuid
               AND latency_ms > budget_ms), 0)::bigint AS canary_max,
           COALESCE(SUM(count) FILTER (WHERE deployment_id = sqlc.arg(stable_id)::uuid
               AND latency_ms > budget_ms AND latency_ms <> ambiguous_upper), 0)::bigint AS stable_min,
           COALESCE(SUM(count) FILTER (WHERE deployment_id = sqlc.arg(stable_id)::uuid
               AND latency_ms > budget_ms), 0)::bigint AS stable_max
    FROM sampled
    WHERE NOT (SELECT truncated FROM sample_limit)
    GROUP BY route, method, date_bin(interval '1 minute', received_at, 'epoch'::timestamptz)
), matched AS (
    SELECT *, canary > 0 AND stable > 0 AS paired FROM minute
), totals AS (
    SELECT route, method,
           SUM(canary)::bigint AS observed_canary_requests,
           COALESCE(SUM(canary) FILTER (WHERE paired), 0)::bigint AS canary_requests,
           COALESCE(SUM(stable) FILTER (WHERE paired), 0)::bigint AS stable_requests,
           COALESCE(SUM(canary_min) FILTER (WHERE paired), 0)::bigint AS canary_min,
           COALESCE(SUM(canary_max) FILTER (WHERE paired), 0)::bigint AS canary_max,
           COALESCE(SUM(stable_min) FILTER (WHERE paired), 0)::bigint AS stable_min,
           COALESCE(SUM(stable_max) FILTER (WHERE paired), 0)::bigint AS stable_max,
           COALESCE(SUM(stable_min::numeric * canary / NULLIF(stable, 0)) FILTER (WHERE paired), 0) AS expected_min,
           COALESCE(SUM(stable_max::numeric * canary / NULLIF(stable, 0)) FILTER (WHERE paired), 0) AS expected_max,
           COALESCE(array_agg(bucket ORDER BY bucket) FILTER (WHERE paired), '{}'::timestamptz[])::timestamptz[] AS matched_minutes
    FROM matched
    GROUP BY route, method
    HAVING SUM(canary) > 0
), scored AS (
    SELECT *, CASE
        WHEN canary_requests < sqlc.arg(min_requests)::bigint OR stable_requests < sqlc.arg(min_requests)::bigint THEN 'insufficient_samples'
        WHEN canary_min - expected_max > 0 THEN 'increase'
        WHEN canary_max - expected_min <= 0 THEN 'no_increase'
        ELSE 'uncertain'
    END::text AS status
    FROM totals
), summary AS (
    SELECT sample_limit.truncated, (SELECT count(*) > 25 FROM scored) AS more_routes FROM sample_limit
)
SELECT COALESCE(s.route, '')::text AS route, COALESCE(s.method, '')::text AS method,
       COALESCE(s.status, '')::text AS status,
       COALESCE(s.observed_canary_requests, 0)::bigint AS observed_canary_requests,
       COALESCE(s.canary_requests, 0)::bigint AS canary_requests,
       COALESCE(s.stable_requests, 0)::bigint AS stable_requests,
       COALESCE(s.canary_min, 0)::bigint AS canary_min, COALESCE(s.canary_max, 0)::bigint AS canary_max,
       COALESCE(s.stable_min, 0)::bigint AS stable_min, COALESCE(s.stable_max, 0)::bigint AS stable_max,
       COALESCE(s.expected_min, 0)::double precision AS expected_min,
       COALESCE(s.expected_max, 0)::double precision AS expected_max,
       COALESCE(s.canary_min - s.expected_max, 0)::double precision AS impact_min,
       COALESCE(s.canary_max - s.expected_min, 0)::double precision AS impact_max,
       COALESCE(s.matched_minutes, '{}'::timestamptz[])::timestamptz[] AS matched_minutes,
       summary.truncated, summary.more_routes::bool AS more_routes
FROM summary
LEFT JOIN scored s ON true
ORDER BY CASE s.status WHEN 'increase' THEN 0 WHEN 'uncertain' THEN 1 WHEN 'no_increase' THEN 2 ELSE 3 END,
    CASE WHEN s.status <> 'insufficient_samples' THEN s.canary_min - s.expected_max END DESC NULLS LAST,
    s.observed_canary_requests DESC, s.route, s.method
LIMIT 25;
