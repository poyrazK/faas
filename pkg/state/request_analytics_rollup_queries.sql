-- name: AddRequestAnalyticsMinutes :exec
-- ADR-20261103113952: add one apid flush of per-minute rollups. Row i of
-- the parallel arrays takes latency_hist from latency_hists[i*45+1 : i*45+45];
-- the CHECK on latency_hist rejects a flattened array of another width. The
-- update is additive, so apid replicas flushing the same key add up.
INSERT INTO request_analytics_minutes AS m (
    app_id, bucket_start, dimension_kind, dimension, method, status, deployment_id,
    account_id, requests, error_requests, cold_boots, request_time_ms, latency_max_ms, latency_hist
)
SELECT r.app_id, r.bucket_start, r.dimension_kind, r.dimension, r.method, r.status, r.deployment_id,
       r.account_id, r.requests, r.error_requests, r.cold_boots, r.request_time_ms, r.latency_max_ms,
       (sqlc.arg(latency_hists)::bigint[])[(r.ord - 1) * 45 + 1 : r.ord * 45]
FROM (
    SELECT unnest(sqlc.arg(app_ids)::uuid[]) AS app_id,
           unnest(sqlc.arg(bucket_starts)::timestamptz[]) AS bucket_start,
           unnest(sqlc.arg(dimension_kinds)::text[]) AS dimension_kind,
           unnest(sqlc.arg(dimensions)::text[]) AS dimension,
           unnest(sqlc.arg(methods)::text[]) AS method,
           unnest(sqlc.arg(statuses)::smallint[]) AS status,
           unnest(sqlc.arg(deployment_ids)::uuid[]) AS deployment_id,
           unnest(sqlc.arg(account_ids)::uuid[]) AS account_id,
           unnest(sqlc.arg(requests)::bigint[]) AS requests,
           unnest(sqlc.arg(error_requests)::bigint[]) AS error_requests,
           unnest(sqlc.arg(cold_boots)::bigint[]) AS cold_boots,
           unnest(sqlc.arg(request_time_ms)::bigint[]) AS request_time_ms,
           unnest(sqlc.arg(latency_max_ms)::int[]) AS latency_max_ms,
           generate_series(1, cardinality(sqlc.arg(app_ids)::uuid[])) AS ord
) AS r
-- A purged app's late flush is skipped: its rows would outlive the purge.
-- KEY SHARE waits out a purge in progress (it holds the app row FOR UPDATE
-- before deleting rollups), then drops the gone app, before this flush
-- locks any of its rollup rows: no orphan rows and no lock cycle.
JOIN apps a ON a.id = r.app_id
FOR KEY SHARE OF a
ON CONFLICT (app_id, bucket_start, dimension_kind, dimension, method, status, deployment_id) DO UPDATE
SET requests = m.requests + EXCLUDED.requests,
    error_requests = m.error_requests + EXCLUDED.error_requests,
    cold_boots = m.cold_boots + EXCLUDED.cold_boots,
    request_time_ms = m.request_time_ms + EXCLUDED.request_time_ms,
    latency_max_ms = GREATEST(m.latency_max_ms, EXCLUDED.latency_max_ms),
    latency_hist = request_analytics_hist_add(COALESCE(m.latency_hist, array_fill(0::bigint, ARRAY[45])), EXCLUDED.latency_hist);

-- name: AddRequestAnalyticsHours :exec
-- ADR-20261103113952 amendment 2: the same flush folded to UTC hours, in
-- the same shape as AddRequestAnalyticsMinutes.
INSERT INTO request_analytics_hours AS m (
    app_id, bucket_start, dimension_kind, dimension, method, status, deployment_id,
    account_id, requests, error_requests, cold_boots, request_time_ms, latency_max_ms, latency_hist
)
SELECT r.app_id, r.bucket_start, r.dimension_kind, r.dimension, r.method, r.status, r.deployment_id,
       r.account_id, r.requests, r.error_requests, r.cold_boots, r.request_time_ms, r.latency_max_ms,
       (sqlc.arg(latency_hists)::bigint[])[(r.ord - 1) * 45 + 1 : r.ord * 45]
FROM (
    SELECT unnest(sqlc.arg(app_ids)::uuid[]) AS app_id,
           unnest(sqlc.arg(bucket_starts)::timestamptz[]) AS bucket_start,
           unnest(sqlc.arg(dimension_kinds)::text[]) AS dimension_kind,
           unnest(sqlc.arg(dimensions)::text[]) AS dimension,
           unnest(sqlc.arg(methods)::text[]) AS method,
           unnest(sqlc.arg(statuses)::smallint[]) AS status,
           unnest(sqlc.arg(deployment_ids)::uuid[]) AS deployment_id,
           unnest(sqlc.arg(account_ids)::uuid[]) AS account_id,
           unnest(sqlc.arg(requests)::bigint[]) AS requests,
           unnest(sqlc.arg(error_requests)::bigint[]) AS error_requests,
           unnest(sqlc.arg(cold_boots)::bigint[]) AS cold_boots,
           unnest(sqlc.arg(request_time_ms)::bigint[]) AS request_time_ms,
           unnest(sqlc.arg(latency_max_ms)::int[]) AS latency_max_ms,
           generate_series(1, cardinality(sqlc.arg(app_ids)::uuid[])) AS ord
) AS r
-- A purged app's late flush is skipped: its rows would outlive the purge.
-- KEY SHARE waits out a purge in progress (it holds the app row FOR UPDATE
-- before deleting rollups), then drops the gone app, before this flush
-- locks any of its rollup rows: no orphan rows and no lock cycle.
JOIN apps a ON a.id = r.app_id
FOR KEY SHARE OF a
ON CONFLICT (app_id, bucket_start, dimension_kind, dimension, method, status, deployment_id) DO UPDATE
SET requests = m.requests + EXCLUDED.requests,
    error_requests = m.error_requests + EXCLUDED.error_requests,
    cold_boots = m.cold_boots + EXCLUDED.cold_boots,
    request_time_ms = m.request_time_ms + EXCLUDED.request_time_ms,
    latency_max_ms = GREATEST(m.latency_max_ms, EXCLUDED.latency_max_ms),
    latency_hist = request_analytics_hist_add(COALESCE(m.latency_hist, array_fill(0::bigint, ARRAY[45])), EXCLUDED.latency_hist);

-- name: RecordRequestAnalyticsRollupCoverage :exec
-- The first flush that holds an app's rows records its minute, for both
-- tiers. A later, earlier minute (a replica's late flush) moves either back;
-- an app whose coverage predates the hourly tier gets hours_covered_since
-- from its first flush after it. An app that is gone is skipped.
INSERT INTO request_analytics_rollup_coverage AS c (app_id, covered_since, hours_covered_since)
SELECT a.id, n.covered_since, n.covered_since
FROM (
    SELECT unnest(sqlc.arg(app_ids)::uuid[]) AS app_id,
           unnest(sqlc.arg(covered_since)::timestamptz[]) AS covered_since
) AS n
JOIN apps a ON a.id = n.app_id
ON CONFLICT (app_id) DO UPDATE
SET covered_since = LEAST(c.covered_since, EXCLUDED.covered_since),
    hours_covered_since = LEAST(COALESCE(c.hours_covered_since, EXCLUDED.hours_covered_since), EXCLUDED.hours_covered_since)
WHERE EXCLUDED.covered_since < c.covered_since
   OR c.hours_covered_since IS NULL
   OR EXCLUDED.hours_covered_since < c.hours_covered_since;

-- name: GetRequestAnalyticsRollupCoverage :one
SELECT covered_since, hours_covered_since FROM request_analytics_rollup_coverage WHERE app_id = $1;

-- name: RequestAnalyticsRollupGroups :many
-- ADR-20261103113952: analytics totals from the rollups. Whole hours in
-- [hours_from, hours_until) come from the hourly tier and the minutes on
-- either side from the minute tier (amendment 2); callers pass an empty
-- hour range to read minutes only. Groups are (dimension, method) over the
-- window, top sqlc.arg(group_limit) by requests, the rest folded into one
-- __other__ group; with hourly they are also split by UTC bucket (callers
-- zero-fill). group_by 'status' groups the route rows by HTTP status and
-- 'status_class' by its class (2xx, 5xx). The route/method filter applies to
-- route rows only, so callers pass group_by 'route', 'status' or
-- 'status_class' with it. So does the status filter (status_min to
-- status_max, both 0 for none): only route rows carry a status, the other
-- kinds are written with status 0. A bucket counts when it starts inside the
-- window. latency_hist is the groups' merged histogram, summed bucket by
-- bucket; callers turn it into percentiles. A row holds its histogram in
-- latency_hist, latency_hist_int4 or, while two releases write, both
-- (amendment 3), so each bucket adds the two. filtered is not materialized:
-- the top-group pass reads no histograms.
WITH filtered AS NOT MATERIALIZED (
    SELECT bucket_start, dimension_kind, dimension, method, status,
           requests, error_requests, cold_boots, request_time_ms, latency_max_ms, latency_hist, latency_hist_int4
    FROM request_analytics_minutes AS rm
    WHERE rm.app_id = sqlc.arg(app_id)
      AND rm.account_id = sqlc.arg(account_id)
      AND rm.dimension_kind = CASE WHEN sqlc.arg(group_by)::text IN ('status', 'status_class') THEN 'route' ELSE sqlc.arg(group_by)::text END
      AND (sqlc.arg(status_max)::int = 0 OR rm.status BETWEEN sqlc.arg(status_min)::int AND sqlc.arg(status_max)::int)
      AND ((rm.bucket_start >= sqlc.arg(window_from)::timestamptz AND rm.bucket_start < sqlc.arg(hours_from)::timestamptz)
        OR (rm.bucket_start >= sqlc.arg(hours_until)::timestamptz AND rm.bucket_start < sqlc.arg(window_until)::timestamptz))
    UNION ALL
    SELECT bucket_start, dimension_kind, dimension, method, status,
           requests, error_requests, cold_boots, request_time_ms, latency_max_ms, latency_hist, latency_hist_int4
    FROM request_analytics_hours AS rh
    WHERE rh.app_id = sqlc.arg(app_id)
      AND rh.account_id = sqlc.arg(account_id)
      AND rh.dimension_kind = CASE WHEN sqlc.arg(group_by)::text IN ('status', 'status_class') THEN 'route' ELSE sqlc.arg(group_by)::text END
      AND (sqlc.arg(status_max)::int = 0 OR rh.status BETWEEN sqlc.arg(status_min)::int AND sqlc.arg(status_max)::int)
      AND rh.bucket_start >= sqlc.arg(hours_from)::timestamptz
      AND rh.bucket_start <  sqlc.arg(hours_until)::timestamptz
), grouped AS NOT MATERIALIZED (
    SELECT CASE WHEN sqlc.arg(hourly)::bool THEN date_bin(make_interval(mins => COALESCE(NULLIF(sqlc.arg(bucket_minutes)::int, 0), 60)), bucket_start, 'epoch'::timestamptz)
                ELSE 'epoch'::timestamptz END AS bucket,
           CASE sqlc.arg(group_by)::text WHEN 'status' THEN status::text
                WHEN 'status_class' THEN (status / 100)::text || 'xx' ELSE dimension END AS dimension,
           CASE WHEN sqlc.arg(group_by)::text = 'route' THEN request_analytics_method(method) ELSE '' END AS method,
           requests, error_requests, cold_boots, request_time_ms, latency_max_ms, latency_hist, latency_hist_int4
    FROM filtered
    WHERE (sqlc.arg(route)::text = '' OR dimension = sqlc.arg(route)::text)
      AND (sqlc.arg(method)::text = '' OR request_analytics_method(method) = sqlc.arg(method)::text)
), top_groups AS (
    SELECT dimension, method
    FROM grouped
    GROUP BY dimension, method
    ORDER BY SUM(requests) DESC, dimension ASC, method ASC
    LIMIT sqlc.arg(group_limit)::int
)
SELECT f.bucket::timestamptz AS bucket,
       COALESCE(t.dimension, '__other__')::text AS dimension,
       COALESCE(t.method, '')::text AS method,
       SUM(f.requests)::bigint AS requests,
       SUM(f.error_requests)::bigint AS error_requests,
       SUM(f.cold_boots)::bigint AS cold_boots,
       SUM(f.request_time_ms)::bigint AS request_time_ms,
       MAX(f.latency_max_ms)::int AS latency_max_ms,
       ARRAY[
           SUM(COALESCE(f.latency_hist[1], 0) + COALESCE(f.latency_hist_int4[1], 0)), SUM(COALESCE(f.latency_hist[2], 0) + COALESCE(f.latency_hist_int4[2], 0)), SUM(COALESCE(f.latency_hist[3], 0) + COALESCE(f.latency_hist_int4[3], 0)),
           SUM(COALESCE(f.latency_hist[4], 0) + COALESCE(f.latency_hist_int4[4], 0)), SUM(COALESCE(f.latency_hist[5], 0) + COALESCE(f.latency_hist_int4[5], 0)), SUM(COALESCE(f.latency_hist[6], 0) + COALESCE(f.latency_hist_int4[6], 0)),
           SUM(COALESCE(f.latency_hist[7], 0) + COALESCE(f.latency_hist_int4[7], 0)), SUM(COALESCE(f.latency_hist[8], 0) + COALESCE(f.latency_hist_int4[8], 0)), SUM(COALESCE(f.latency_hist[9], 0) + COALESCE(f.latency_hist_int4[9], 0)),
           SUM(COALESCE(f.latency_hist[10], 0) + COALESCE(f.latency_hist_int4[10], 0)), SUM(COALESCE(f.latency_hist[11], 0) + COALESCE(f.latency_hist_int4[11], 0)), SUM(COALESCE(f.latency_hist[12], 0) + COALESCE(f.latency_hist_int4[12], 0)),
           SUM(COALESCE(f.latency_hist[13], 0) + COALESCE(f.latency_hist_int4[13], 0)), SUM(COALESCE(f.latency_hist[14], 0) + COALESCE(f.latency_hist_int4[14], 0)), SUM(COALESCE(f.latency_hist[15], 0) + COALESCE(f.latency_hist_int4[15], 0)),
           SUM(COALESCE(f.latency_hist[16], 0) + COALESCE(f.latency_hist_int4[16], 0)), SUM(COALESCE(f.latency_hist[17], 0) + COALESCE(f.latency_hist_int4[17], 0)), SUM(COALESCE(f.latency_hist[18], 0) + COALESCE(f.latency_hist_int4[18], 0)),
           SUM(COALESCE(f.latency_hist[19], 0) + COALESCE(f.latency_hist_int4[19], 0)), SUM(COALESCE(f.latency_hist[20], 0) + COALESCE(f.latency_hist_int4[20], 0)), SUM(COALESCE(f.latency_hist[21], 0) + COALESCE(f.latency_hist_int4[21], 0)),
           SUM(COALESCE(f.latency_hist[22], 0) + COALESCE(f.latency_hist_int4[22], 0)), SUM(COALESCE(f.latency_hist[23], 0) + COALESCE(f.latency_hist_int4[23], 0)), SUM(COALESCE(f.latency_hist[24], 0) + COALESCE(f.latency_hist_int4[24], 0)),
           SUM(COALESCE(f.latency_hist[25], 0) + COALESCE(f.latency_hist_int4[25], 0)), SUM(COALESCE(f.latency_hist[26], 0) + COALESCE(f.latency_hist_int4[26], 0)), SUM(COALESCE(f.latency_hist[27], 0) + COALESCE(f.latency_hist_int4[27], 0)),
           SUM(COALESCE(f.latency_hist[28], 0) + COALESCE(f.latency_hist_int4[28], 0)), SUM(COALESCE(f.latency_hist[29], 0) + COALESCE(f.latency_hist_int4[29], 0)), SUM(COALESCE(f.latency_hist[30], 0) + COALESCE(f.latency_hist_int4[30], 0)),
           SUM(COALESCE(f.latency_hist[31], 0) + COALESCE(f.latency_hist_int4[31], 0)), SUM(COALESCE(f.latency_hist[32], 0) + COALESCE(f.latency_hist_int4[32], 0)), SUM(COALESCE(f.latency_hist[33], 0) + COALESCE(f.latency_hist_int4[33], 0)),
           SUM(COALESCE(f.latency_hist[34], 0) + COALESCE(f.latency_hist_int4[34], 0)), SUM(COALESCE(f.latency_hist[35], 0) + COALESCE(f.latency_hist_int4[35], 0)), SUM(COALESCE(f.latency_hist[36], 0) + COALESCE(f.latency_hist_int4[36], 0)),
           SUM(COALESCE(f.latency_hist[37], 0) + COALESCE(f.latency_hist_int4[37], 0)), SUM(COALESCE(f.latency_hist[38], 0) + COALESCE(f.latency_hist_int4[38], 0)), SUM(COALESCE(f.latency_hist[39], 0) + COALESCE(f.latency_hist_int4[39], 0)),
           SUM(COALESCE(f.latency_hist[40], 0) + COALESCE(f.latency_hist_int4[40], 0)), SUM(COALESCE(f.latency_hist[41], 0) + COALESCE(f.latency_hist_int4[41], 0)), SUM(COALESCE(f.latency_hist[42], 0) + COALESCE(f.latency_hist_int4[42], 0)),
           SUM(COALESCE(f.latency_hist[43], 0) + COALESCE(f.latency_hist_int4[43], 0)), SUM(COALESCE(f.latency_hist[44], 0) + COALESCE(f.latency_hist_int4[44], 0)), SUM(COALESCE(f.latency_hist[45], 0) + COALESCE(f.latency_hist_int4[45], 0))
       ]::bigint[] AS latency_hist
FROM grouped AS f
LEFT JOIN top_groups AS t ON t.dimension = f.dimension AND t.method = f.method
GROUP BY f.bucket, t.dimension, t.method
ORDER BY 1 ASC, 4 DESC, 2 ASC, 3 ASC;

-- name: RecordRequestAnalyticsRollupGaps :exec
-- ADR-20261103113952 amendment 1: app minutes whose rollups apid lost.
INSERT INTO request_analytics_rollup_gaps (app_id, bucket_start)
SELECT g.app_id, g.bucket_start
FROM (
    SELECT unnest(sqlc.arg(app_ids)::uuid[]) AS app_id,
           unnest(sqlc.arg(bucket_starts)::timestamptz[]) AS bucket_start
) AS g
JOIN apps a ON a.id = g.app_id
FOR KEY SHARE OF a
ON CONFLICT (app_id, bucket_start) DO NOTHING;

-- name: RequestAnalyticsRollupHasGap :one
-- Whether any minute starting inside the window lost rollups.
SELECT EXISTS (
    SELECT 1 FROM request_analytics_rollup_gaps
    WHERE app_id = sqlc.arg(app_id)
      AND bucket_start >= sqlc.arg(window_from)::timestamptz
      AND bucket_start <  sqlc.arg(window_until)::timestamptz
)::bool AS has_gap;

-- name: RequestAnalyticsRollupRouteDeployments :many
-- Requests per route, method and deployment from the rollups, for the
-- analytics route and deployment cost splits; tiers split as in
-- RequestAnalyticsRollupGroups.
WITH filtered AS NOT MATERIALIZED (
    SELECT dimension, method, deployment_id, requests
    FROM request_analytics_minutes AS rm
    WHERE rm.app_id = sqlc.arg(app_id)
      AND rm.account_id = sqlc.arg(account_id)
      AND rm.dimension_kind = 'route'
      AND ((rm.bucket_start >= sqlc.arg(window_from)::timestamptz AND rm.bucket_start < sqlc.arg(hours_from)::timestamptz)
        OR (rm.bucket_start >= sqlc.arg(hours_until)::timestamptz AND rm.bucket_start < sqlc.arg(window_until)::timestamptz))
    UNION ALL
    SELECT dimension, method, deployment_id, requests
    FROM request_analytics_hours AS rh
    WHERE rh.app_id = sqlc.arg(app_id)
      AND rh.account_id = sqlc.arg(account_id)
      AND rh.dimension_kind = 'route'
      AND rh.bucket_start >= sqlc.arg(hours_from)::timestamptz
      AND rh.bucket_start <  sqlc.arg(hours_until)::timestamptz
)
SELECT dimension::text AS route,
       request_analytics_method(method)::text AS method,
       deployment_id::uuid AS deployment_id,
       SUM(requests)::bigint AS requests
FROM filtered
GROUP BY dimension, request_analytics_method(method), deployment_id;

-- name: RequestTelemetryExistsBetween :one
-- Whether the app has raw telemetry received in [window_from, window_until).
-- Analytics backdates a rollup tier's coverage over a span with none
-- (ADR-20261103113952 amendment 4).
SELECT EXISTS (
    SELECT 1 FROM request_telemetry
    WHERE app_id = sqlc.arg(app_id)
      AND received_at >= sqlc.arg(window_from)::timestamptz
      AND received_at <  sqlc.arg(window_until)::timestamptz
)::bool AS has_rows;

-- name: RecordRequestAnalyticsRollupGapsFromTelemetry :exec
-- ADR-20261103113952 amendment 4: after apid stopped without writing its
-- pending rollups, mark every app minute with raw telemetry in the span it
-- may have held as lost.
INSERT INTO request_analytics_rollup_gaps (app_id, bucket_start)
SELECT DISTINCT rt.app_id, date_bin('1 minute', rt.received_at, 'epoch'::timestamptz)
FROM request_telemetry rt
JOIN apps a ON a.id = rt.app_id
WHERE rt.received_at >= sqlc.arg(window_from)::timestamptz
  AND rt.received_at <  sqlc.arg(window_until)::timestamptz
ON CONFLICT (app_id, bucket_start) DO NOTHING;

-- name: ClaimRequestAnalyticsRollupBatch :execrows
-- ADR-20261103113952 amendment 5: record a gateway rollup batch in the
-- transaction that applies it; 0 rows means the batch was applied before.
INSERT INTO request_analytics_rollup_batches (batch_id, node_id)
VALUES (sqlc.arg(batch_id), sqlc.arg(node_id))
ON CONFLICT (batch_id) DO NOTHING;

-- name: RequestAnalyticsRollupByDeployment :many
WITH window_rows AS (
 SELECT app_id,account_id,bucket_start,dimension_kind,dimension,method,deployment_id,requests FROM request_analytics_minutes m
 WHERE m.app_id=sqlc.arg(app_id)::uuid AND m.account_id=sqlc.arg(account_id)::uuid AND m.dimension_kind='route'
 AND ((m.bucket_start>=sqlc.arg(window_from)::timestamptz AND m.bucket_start<sqlc.arg(hours_from)::timestamptz)
 OR (m.bucket_start>=sqlc.arg(hours_until)::timestamptz AND m.bucket_start<sqlc.arg(window_until)::timestamptz))
 UNION ALL
 SELECT app_id,account_id,bucket_start,dimension_kind,dimension,method,deployment_id,requests FROM request_analytics_hours m
 WHERE m.app_id=sqlc.arg(app_id)::uuid AND m.account_id=sqlc.arg(account_id)::uuid AND m.dimension_kind='route'
 AND m.bucket_start>=sqlc.arg(hours_from)::timestamptz AND m.bucket_start<sqlc.arg(hours_until)::timestamptz
), per_deployment AS (
 SELECT m.deployment_id::text AS deployment_id,
  coalesce(max(d.commit_sha),'')::text AS commit_sha,coalesce(max(d.tag),'')::text AS deployment_tag,
  coalesce(max(to_char(d.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"')),'')::text AS deployment_created_at,
  sum(m.requests)::bigint AS requests
 FROM window_rows m LEFT JOIN deployments d ON d.id=m.deployment_id AND d.app_id=m.app_id
 WHERE m.app_id=sqlc.arg(app_id)::uuid AND m.account_id=sqlc.arg(account_id)::uuid
   AND m.dimension_kind='route' AND m.bucket_start>=sqlc.arg(window_from)::timestamptz AND m.bucket_start<sqlc.arg(window_until)::timestamptz
 GROUP BY m.deployment_id
)
SELECT *,sum(requests) OVER()::bigint AS total_requests FROM per_deployment
ORDER BY requests DESC,deployment_id ASC LIMIT sqlc.arg(deployment_limit)::integer;

-- name: RequestAnalyticsRollupByRouteDeployment :many
-- Per-route deployment split for the customer analytics window. Routes are
-- bounded to the same top-N surface as route analytics, and each route keeps
-- only its top deployments by request count; the remaining revisions are
-- folded into __other__ so the response cardinality is bounded by
-- route_limit * (deployment_limit + 1).
WITH window_rows AS (
 SELECT app_id,account_id,bucket_start,dimension_kind,dimension,method,deployment_id,requests FROM request_analytics_minutes m
 WHERE m.app_id=sqlc.arg(app_id)::uuid AND m.account_id=sqlc.arg(account_id)::uuid AND m.dimension_kind='route'
 AND ((m.bucket_start>=sqlc.arg(window_from)::timestamptz AND m.bucket_start<sqlc.arg(hours_from)::timestamptz)
 OR (m.bucket_start>=sqlc.arg(hours_until)::timestamptz AND m.bucket_start<sqlc.arg(window_until)::timestamptz))
 UNION ALL
 SELECT app_id,account_id,bucket_start,dimension_kind,dimension,method,deployment_id,requests FROM request_analytics_hours m
 WHERE m.app_id=sqlc.arg(app_id)::uuid AND m.account_id=sqlc.arg(account_id)::uuid AND m.dimension_kind='route'
 AND m.bucket_start>=sqlc.arg(hours_from)::timestamptz AND m.bucket_start<sqlc.arg(hours_until)::timestamptz
), filtered AS (
    SELECT m.dimension AS route,request_analytics_method(m.method)::text AS method,m.deployment_id::text AS deployment_id,
           coalesce(d.commit_sha,'') AS commit_sha,coalesce(d.tag,'') AS deployment_tag,
           coalesce(to_char(d.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),'') AS deployment_created_at,
           m.requests AS request_count,false AS guest_resource_usage_available,0::integer AS guest_cpu_time_ms
    FROM window_rows m LEFT JOIN deployments d ON d.id=m.deployment_id AND d.app_id=m.app_id
    WHERE m.app_id=sqlc.arg(app_id)::uuid AND m.account_id=sqlc.arg(account_id)::uuid
      AND m.dimension_kind='route' AND m.bucket_start>=sqlc.arg(window_from)::timestamptz AND m.bucket_start<sqlc.arg(window_until)::timestamptz
), per_route_deployment AS (
    SELECT route,
           method,
           deployment_id,
           COALESCE(MAX(NULLIF(commit_sha, '')), '') AS commit_sha,
           COALESCE(MAX(NULLIF(deployment_tag, '')), '') AS deployment_tag,
           COALESCE(MAX(NULLIF(deployment_created_at, '')), '') AS deployment_created_at,
           SUM(request_count)::bigint AS requests,
           COALESCE(SUM(request_count) FILTER (WHERE guest_resource_usage_available), 0)::bigint AS guest_cpu_measured_requests,
           COALESCE(
               ROUND(
                   SUM(guest_cpu_time_ms::numeric * request_count)
                       FILTER (WHERE guest_resource_usage_available)
                   / NULLIF(SUM(request_count) FILTER (WHERE guest_resource_usage_available), 0)
               ),
               0
           )::int AS guest_cpu_avg_ms
    FROM filtered
    GROUP BY route, method, deployment_id
), top_routes AS (
    SELECT route, method
    FROM per_route_deployment
    GROUP BY route, method
    ORDER BY SUM(requests) DESC, route ASC, method ASC
    LIMIT sqlc.arg('route_limit')::int
), ranked_deployments AS (
    SELECT per_route_deployment.*,
           ROW_NUMBER() OVER (
               PARTITION BY per_route_deployment.route, per_route_deployment.method
               ORDER BY per_route_deployment.requests DESC, per_route_deployment.deployment_id ASC
           ) AS deployment_rank
    FROM per_route_deployment
    JOIN top_routes USING (route, method)
)
SELECT route,
       method,
       CASE WHEN deployment_rank <= sqlc.arg('deployment_limit')::int THEN deployment_id ELSE '__other__' END AS deployment_id,
       CASE WHEN MAX(deployment_rank) <= sqlc.arg('deployment_limit')::int THEN COALESCE(MAX(commit_sha), '') ELSE '' END AS commit_sha,
       CASE WHEN MAX(deployment_rank) <= sqlc.arg('deployment_limit')::int THEN COALESCE(MAX(deployment_tag), '') ELSE '' END AS deployment_tag,
       CASE WHEN MAX(deployment_rank) <= sqlc.arg('deployment_limit')::int THEN COALESCE(MAX(deployment_created_at), '') ELSE '' END AS deployment_created_at,
       SUM(requests)::bigint AS requests,
       CASE WHEN MAX(deployment_rank) > sqlc.arg('deployment_limit')::int THEN 0
            ELSE COALESCE(MAX(guest_cpu_measured_requests), 0)::bigint END AS guest_cpu_measured_requests,
       CASE WHEN MAX(deployment_rank) > sqlc.arg('deployment_limit')::int THEN 0
            ELSE COALESCE(MAX(guest_cpu_avg_ms), 0)::int END AS guest_cpu_avg_ms
FROM ranked_deployments
GROUP BY route,
         method,
         CASE WHEN deployment_rank <= sqlc.arg('deployment_limit')::int THEN deployment_id ELSE '__other__' END
ORDER BY route ASC,
         method ASC,
         CASE WHEN CASE WHEN deployment_rank <= sqlc.arg('deployment_limit')::int THEN deployment_id ELSE '__other__' END = '__other__' THEN 1 ELSE 0 END,
         MAX(deployment_created_at) DESC,
         CASE WHEN deployment_rank <= sqlc.arg('deployment_limit')::int THEN deployment_id ELSE '__other__' END ASC;


-- name: RecordRequestAnalyticsWindow :exec
WITH audit AS (
 INSERT INTO request_analytics_rollup_audit(app_id,audited_since)
 VALUES(sqlc.arg(app_id)::uuid,clock_timestamp()) ON CONFLICT(app_id) DO NOTHING
 RETURNING app_id
)
INSERT INTO request_analytics_rollup_windows(id,app_id,bucket_start,state,late)
VALUES(sqlc.arg(id)::uuid,sqlc.arg(app_id)::uuid,sqlc.arg(bucket_start)::timestamptz,sqlc.arg(state)::text,
 sqlc.arg(late)::boolean OR EXISTS(SELECT 1 FROM request_analytics_minutes m WHERE m.app_id=sqlc.arg(app_id)::uuid AND m.bucket_start=sqlc.arg(bucket_start)::timestamptz))
ON CONFLICT(id) DO NOTHING;

-- name: CompleteRequestAnalyticsWindow :exec
DELETE FROM request_analytics_rollup_windows WHERE id=sqlc.arg(id)::uuid AND state='pending';

-- name: RequestAnalyticsCoverageGaps :many
SELECT g.app_id::uuid AS app_id, g.reason::text AS reason
FROM request_analytics_coverage_gaps(
 sqlc.arg(app_ids)::uuid[], sqlc.narg(admission_until)::timestamptz,
 sqlc.arg(window_until)::timestamptz, sqlc.arg(window_from)::timestamptz, sqlc.arg(rollups)::boolean
) g ORDER BY g.app_id, g.reason;

-- name: RequestTelemetryCaptureCoverageGaps :many
-- Prefer independent gateway counting proof for rollups, while raw responses
-- require raw delivery proof. Later heartbeats never rewrite historical proof.
WITH scope AS (
 SELECT DISTINCT unnest(sqlc.arg(app_ids)::uuid[]) AS app_id
), participating_nodes AS (
 -- A node that went silent may still have served the window, but one that
 -- finished draining out of the fleet before it began served none of it
 -- (prod 2026-11-24: two nodes retired days earlier left every window
 -- telemetry_coverage_unknown).
 SELECT w.node_name FROM request_analytics_coverage_watermarks w WHERE w.registered_at < sqlc.arg(window_until)::timestamptz
 AND NOT EXISTS(SELECT 1 FROM compute_nodes c WHERE c.name=w.node_name AND NOT c.active
  AND c.drain_completed_at <= sqlc.arg(window_from)::timestamptz AND w.source_at <= c.drain_completed_at)
 UNION
 SELECT name AS node_name FROM compute_nodes WHERE active AND created_at < sqlc.arg(window_until)::timestamptz
 UNION
 SELECT node_name FROM request_analytics_coverage_intervals WHERE covered_since < sqlc.arg(window_until)::timestamptz AND covered_until>=sqlc.arg(window_from)::timestamptz
), evidence AS (
 SELECT n.node_name, CASE WHEN sqlc.arg(rollups)::boolean AND EXISTS(
 SELECT 1 FROM request_analytics_coverage_intervals i WHERE i.node_name=n.node_name AND i.source_kind='analytics'
 AND i.covered_since<=sqlc.arg(window_from)::timestamptz AND i.covered_until>=sqlc.arg(window_until)::timestamptz
 ) THEN 'analytics' ELSE 'raw' END::text AS source_kind FROM participating_nodes n
), pending_app_gaps AS (
 SELECT node_name,'raw'::text AS source_kind,app_id,coalesce(pending_since,last_gap_at) AS pending_since FROM request_telemetry_app_gaps WHERE pending_count>0
 UNION ALL
 SELECT node_name,'analytics'::text AS source_kind,app_id,coalesce(pending_since,last_gap_at) AS pending_since FROM request_analytics_app_gaps WHERE pending_count>0
), fresh_raw_coverage AS (
 -- A healthy interval can advance only while the last heartbeat is
 -- within the same 30-second continuity grace as record_telemetry_coverage.
 SELECT node_name,enabled,sampling_basis_points,healthy_since,source_at
 FROM request_telemetry_coverage
 WHERE sqlc.arg(retry_watermark_lag)::boolean AND received_at>=statement_timestamp()-interval '30 seconds'
), missing_coverage AS (
 SELECT e.node_name,e.source_kind,c.node_name IS NULL AS heartbeat_expired,
  c.healthy_since IS NOT NULL AND c.enabled AND c.sampling_basis_points=10000
  AND c.healthy_since<=sqlc.arg(window_from)::timestamptz AND c.source_at<sqlc.arg(window_until)::timestamptz
  AND EXISTS(SELECT 1 FROM compute_nodes n WHERE n.name=c.node_name AND n.active) AS watermark_pending
 FROM evidence e LEFT JOIN fresh_raw_coverage c ON c.node_name=e.node_name AND e.source_kind='raw'
 WHERE NOT EXISTS(
  SELECT 1 FROM request_analytics_coverage_intervals i WHERE i.node_name=e.node_name AND i.source_kind=e.source_kind
   AND i.covered_since<=sqlc.arg(window_from)::timestamptz AND i.covered_until>=sqlc.arg(window_until)::timestamptz
 )
), gaps AS (
 SELECT scope.app_id, 'telemetry_coverage_unknown'::text AS reason FROM scope WHERE NOT EXISTS(SELECT 1 FROM evidence)
 OR (sqlc.arg(rollups)::boolean AND EXISTS(SELECT 1 FROM evidence WHERE source_kind='raw') AND NOT EXISTS(
 SELECT 1 FROM request_analytics_rollup_audit WHERE app_id=scope.app_id AND audited_since<=sqlc.arg(window_from)::timestamptz))
 OR EXISTS(SELECT 1 FROM request_analytics_coverage_gaps g JOIN evidence e USING(node_name,source_kind)
 WHERE g.app_id=scope.app_id AND g.history_incomplete AND g.gap_from>sqlc.arg(window_from)::timestamptz)
 OR EXISTS(SELECT 1 FROM missing_coverage WHERE NOT watermark_pending)
 UNION
 SELECT scope.app_id, 'telemetry_ingestion_pending'::text FROM scope WHERE EXISTS(
 SELECT 1 FROM missing_coverage WHERE watermark_pending)
 UNION
 SELECT scope.app_id, 'telemetry_window_incomplete'::text FROM scope WHERE EXISTS(
 SELECT 1 FROM request_analytics_coverage_gaps g JOIN evidence e USING(node_name,source_kind)
 WHERE g.app_id=scope.app_id AND g.gap_from<sqlc.arg(window_until)::timestamptz AND g.gap_until>=sqlc.arg(window_from)::timestamptz)
 UNION
 -- A live backlog holds rows recorded since it began: since the heartbeat
 -- before the one that first reported it, which had not counted them.
 -- Earlier windows keep their proof.
 -- Loss is a coverage gap, above.
 SELECT scope.app_id, 'telemetry_ingestion_pending'::text FROM scope WHERE EXISTS(
 SELECT 1 FROM pending_app_gaps p JOIN evidence e USING(node_name,source_kind)
 WHERE p.app_id=scope.app_id AND sqlc.arg(window_until)::timestamptz>p.pending_since
 -- An expired raw heartbeat cannot finish proving an uncovered capture,
 -- even if its last report mentioned a backlog.
 AND (NOT sqlc.arg(retry_watermark_lag)::boolean OR NOT EXISTS(
 SELECT 1 FROM missing_coverage m WHERE m.node_name=p.node_name AND m.source_kind=p.source_kind
 AND m.source_kind='raw' AND m.heartbeat_expired)))
 UNION
 -- A pending rollup marker that outlived the rollup cadence was settled by a
 -- rollup that did not clear it if its own minute rolled up; otherwise that
 -- minute was never counted. An hour row proves nothing about one minute.
 SELECT w.app_id, CASE WHEN w.state='lost' THEN 'telemetry_window_incomplete'
 WHEN w.bucket_start>=now()-interval '15 minutes' THEN 'telemetry_ingestion_pending'
 WHEN w.late IS NOT TRUE AND EXISTS(SELECT 1 FROM request_analytics_minutes m WHERE m.app_id=w.app_id AND m.bucket_start=w.bucket_start) THEN NULL
 ELSE 'telemetry_window_incomplete' END
 FROM request_analytics_rollup_windows w JOIN scope USING (app_id) WHERE sqlc.arg(rollups)::boolean
 AND w.bucket_start<sqlc.arg(window_until)::timestamptz AND w.bucket_start+interval '1 minute'>sqlc.arg(window_from)::timestamptz
)
SELECT DISTINCT app_id::uuid AS app_id, reason::text AS reason FROM gaps WHERE reason IS NOT NULL ORDER BY app_id, reason;

-- name: RequestAnalyticsExecutionPathHours :many
-- Read the route denominator and the bounded path cohorts from one snapshot.
-- Merge both histogram representations while old writers remain in service.
SELECT h.bucket_start, h.dimension_kind,
       SUM(h.requests)::bigint AS requests,
       MAX(h.latency_max_ms)::int AS latency_max_ms,
       request_analytics_hist_sum(CASE
           WHEN h.latency_hist_int4 IS NULL THEN h.latency_hist
           WHEN h.latency_hist IS NULL THEN h.latency_hist_int4::bigint[]
           ELSE request_analytics_hist_add(h.latency_hist, h.latency_hist_int4::bigint[])
       END)::bigint[] AS latency_hist
FROM request_analytics_hours AS h
WHERE h.app_id = sqlc.arg(app_id)
  AND h.account_id = sqlc.arg(account_id)
  AND h.dimension = sqlc.arg(route)::text
  AND request_analytics_method(h.method) = sqlc.arg(method)::text
  AND h.bucket_start >= sqlc.arg(window_from)::timestamptz
  AND h.bucket_start < sqlc.arg(window_until)::timestamptz
  AND h.dimension_kind IN ('route', 'route_path_warm', 'route_path_snapshot_restore',
      'route_path_fresh_boot', 'route_path_unknown')
GROUP BY h.bucket_start, h.dimension_kind
ORDER BY h.bucket_start, h.dimension_kind;

-- name: RequestExecutionPathHourlyCoverage :many
-- Only an hourly source that started before the baseline can prove the
-- historical comparison. Delivery evidence is checked for each window.
SELECT c.app_id
FROM request_analytics_rollup_coverage c
WHERE c.app_id = ANY(sqlc.arg(app_ids)::uuid[])
  AND c.hours_covered_since <= sqlc.arg(covered_before)::timestamptz
  AND NOT EXISTS (
      SELECT 1 FROM request_analytics_rollup_gaps g
      WHERE g.app_id = c.app_id AND g.bucket_start >= sqlc.arg(window_from)::timestamptz
        AND g.bucket_start < sqlc.arg(window_until)::timestamptz
  );

-- name: RequestAnalyticsRegressionImpact :many
-- Score both settled periods across the authorized app/owner pairs. Budget
-- ordinals come from the same histogram boundaries as execution path history.
WITH scope AS (
    SELECT unnest(sqlc.arg(app_ids)::uuid[]) AS app_id,
           unnest(sqlc.arg(account_ids)::uuid[]) AS account_id
), hourly AS (
    SELECT h.app_id, h.dimension AS route, request_analytics_method(h.method) AS method, h.bucket_start,
           COALESCE(SUM(h.requests) FILTER (WHERE h.dimension_kind = 'route'), 0)::bigint AS requests,
           COALESCE(SUM(h.requests) FILTER (WHERE h.dimension_kind <> 'route'), 0)::bigint AS path_requests,
           COALESCE(MAX(h.latency_max_ms) FILTER (WHERE h.dimension_kind = 'route'), 0)::int AS max_ms,
           COALESCE(SUM((
               SELECT SUM(COALESCE(h.latency_hist[b.bucket], 0) + COALESCE(h.latency_hist_int4[b.bucket], 0))
               FROM generate_series(sqlc.arg(known_from)::int,
                   cardinality(COALESCE(h.latency_hist, h.latency_hist_int4::bigint[]))) AS b(bucket)
           )) FILTER (WHERE h.dimension_kind = 'route' AND h.latency_max_ms > sqlc.arg(budget_ms)::int), 0)::bigint AS known,
           COALESCE(SUM(COALESCE(h.latency_hist[sqlc.arg(ambiguous_bucket)::int], 0)
                      + COALESCE(h.latency_hist_int4[sqlc.arg(ambiguous_bucket)::int], 0))
               FILTER (WHERE h.dimension_kind = 'route'), 0)::bigint AS ambiguous
    FROM scope
    JOIN request_analytics_hours h ON h.app_id = scope.app_id AND h.account_id = scope.account_id
    WHERE h.bucket_start >= sqlc.arg(window_from)::timestamptz AND h.bucket_start < sqlc.arg(window_until)::timestamptz
      AND h.dimension_kind IN ('route', 'route_path_warm', 'route_path_snapshot_restore',
          'route_path_fresh_boot', 'route_path_unknown')
      AND (left(h.dimension, 1) = '/' OR left(split_part(h.dimension, ' ', 2), 1) = '/')
      AND char_length(h.dimension) <= 256
    GROUP BY h.app_id, h.dimension, request_analytics_method(h.method), h.bucket_start
), periods AS (
    SELECT app_id, route, method, (bucket_start >= sqlc.arg(current_from)::timestamptz) AS latest,
           SUM(requests)::bigint AS requests,
           bool_and(requests = path_requests)::bool AS covered,
           SUM(known)::bigint AS over_min,
           CASE WHEN MAX(max_ms) > sqlc.arg(budget_ms)::int THEN SUM(known + ambiguous)::bigint ELSE 0::bigint END AS over_max
    FROM hourly
    GROUP BY app_id, route, method, (bucket_start >= sqlc.arg(current_from)::timestamptz)
), compared AS (
    SELECT latest.app_id, latest.route, latest.method, latest.requests AS current_requests,
           latest.over_min AS current_min, latest.over_max AS current_max,
           COALESCE(previous.requests, 0)::bigint AS previous_requests,
           COALESCE(previous.over_min, 0)::bigint AS previous_min,
           COALESCE(previous.over_max, 0)::bigint AS previous_max,
           (latest.over_min::numeric * previous.requests - previous.over_max::numeric * latest.requests)
               / NULLIF(previous.requests, 0) AS change_min,
           (latest.over_max::numeric * previous.requests - previous.over_min::numeric * latest.requests)
               / NULLIF(previous.requests, 0) AS change_max,
           latest.covered AND COALESCE(previous.covered, true)
               AND COALESCE(latest.app_id = ANY(sqlc.arg(covered_app_ids)::uuid[]), false) AS covered
    FROM periods latest
    LEFT JOIN periods previous
      ON previous.app_id = latest.app_id AND previous.route = latest.route
      AND previous.method = latest.method AND NOT previous.latest
    WHERE latest.latest AND latest.requests > 0
), classified AS (
    SELECT *, CASE
        WHEN NOT covered THEN 'incomplete_telemetry'
        WHEN previous_requests = 0 THEN 'insufficient_baseline'
        WHEN change_min > 0 THEN 'regression'
        WHEN change_max > 0 THEN 'uncertain'
        ELSE 'stable'
    END::text AS status
    FROM compared
), counts AS (
    SELECT COUNT(*) FILTER (WHERE status = 'insufficient_baseline')::bigint AS insufficient_baselines,
           COUNT(*) FILTER (WHERE status = 'incomplete_telemetry')::bigint AS incomplete_telemetry,
           COUNT(*) FILTER (WHERE status IN ('stable', 'regression', 'uncertain'))::bigint AS compared_routes,
           (COUNT(*) FILTER (WHERE status <> 'stable') > 25)::bool AS more_routes
    FROM classified
)
SELECT COALESCE(c.app_id::text, '')::text AS app_id,
       COALESCE(c.route, '')::text AS route, COALESCE(c.method, '')::text AS method,
       COALESCE(c.status, '')::text AS status,
       COALESCE(c.current_requests, 0)::bigint AS current_requests,
       COALESCE(c.current_min, 0)::bigint AS current_min, COALESCE(c.current_max, 0)::bigint AS current_max,
       COALESCE(c.previous_requests, 0)::bigint AS previous_requests,
       COALESCE(c.previous_min, 0)::bigint AS previous_min, COALESCE(c.previous_max, 0)::bigint AS previous_max,
       counts.insufficient_baselines, counts.incomplete_telemetry, counts.compared_routes, counts.more_routes
FROM counts
LEFT JOIN classified c ON c.status <> 'stable'
ORDER BY CASE c.status WHEN 'regression' THEN 0 WHEN 'uncertain' THEN 1 ELSE 2 END,
    CASE WHEN c.status IN ('regression', 'uncertain') THEN c.change_min END DESC NULLS LAST,
    c.current_requests DESC, c.app_id, c.route, c.method
LIMIT 25;
