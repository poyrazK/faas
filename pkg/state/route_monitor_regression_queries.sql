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

-- name: ReadRouteRegressionEvidence :one
SELECT body FROM route_regression_evidence
WHERE id = sqlc.arg(id)::uuid AND app_id = sqlc.arg(app_id)::uuid AND account_id = sqlc.arg(account_id)::uuid;

-- name: ReadRouteRegressionEvidenceBatch :many
SELECT id, body FROM route_regression_evidence
WHERE id = ANY(sqlc.arg(ids)::uuid[]) AND app_id = sqlc.arg(app_id)::uuid AND account_id = sqlc.arg(account_id)::uuid;

-- name: WriteRouteRegressionEvidence :exec
INSERT INTO route_regression_evidence (id, app_id, account_id, saved_at, body)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(app_id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(saved_at)::timestamptz, sqlc.arg(body)::jsonb)
ON CONFLICT (id) DO UPDATE SET body = EXCLUDED.body, saved_at = EXCLUDED.saved_at
WHERE route_regression_evidence.app_id = EXCLUDED.app_id AND route_regression_evidence.account_id = EXCLUDED.account_id;

-- name: PruneRouteRegressionEvidence :exec
DELETE FROM route_regression_evidence WHERE id IN (
    SELECT id FROM route_regression_evidence WHERE app_id = sqlc.arg(app_id)::uuid
    ORDER BY (COALESCE(body->'rollback'->>'status', '') = 'waiting'
               OR COALESCE(body->'rollback'->>'follow_up_pending', '') = 'true') DESC,
             (COALESCE(body->'rollback'->>'status', '') = 'still_regressed'
               OR (NOT (body ? 'rollback') AND NOT (body ? 'superseded_at')
                   AND COALESCE(body->'updates'->-1->'incident'->>'status', body->'first'->'incident'->>'status') = 'open')) DESC,
             saved_at DESC, id OFFSET 50
);

-- name: RouteRegressionEvidencePaths :many
-- Read only exact production route windows. If the batch exceeds the
-- retained-row budget, the receipt still keeps its proven route totals.
WITH windows AS (
    SELECT (value->>'key')::int AS window_key, (value->>'deployment_id')::uuid AS deployment_id,
           (value->>'from')::timestamptz AS start_at, (value->>'until')::timestamptz AS end_at,
           (value->>'route')::text AS route, (value->>'method')::text AS method,
           (value->>'budget_ms')::int AS budget_ms
    FROM jsonb_array_elements(sqlc.arg(windows)::jsonb)
), sampled AS MATERIALIZED (
    SELECT w.window_key, t.count, t.latency_ms > w.budget_ms AS over_budget,
           CASE WHEN t.execution_path IN ('warm','snapshot_restore','fresh_boot') THEN t.execution_path
                ELSE 'unknown' END::text AS execution_path
    FROM windows w JOIN request_telemetry t
        ON t.app_id = sqlc.arg(app_id)::uuid AND t.account_id = sqlc.arg(account_id)::uuid
        AND t.deployment_id = w.deployment_id AND t.route = w.route AND t.method = w.method
        AND t.received_at >= w.start_at AND t.received_at < w.end_at
        AND NOT t.platform_refusal AND NOT t.deployment_pinned AND NOT t.long_lived
    LIMIT 50001
)
SELECT window_key::int, execution_path::text, SUM(count)::bigint AS requests,
       COALESCE(SUM(count) FILTER (WHERE over_budget), 0)::bigint AS over_budget
FROM sampled WHERE (SELECT count(*) <= 50000 FROM sampled)
GROUP BY window_key, execution_path ORDER BY window_key, execution_path;

-- name: ReadRouteRegressionRollbackCutover :one
-- A plain rollback settles at the deployment's recorded cutover. Checked
-- rollback receipts also carry the operation's DB write time and an app-clock
-- completion; both must describe the current activation of the target.
WITH target AS (
    SELECT d.id, d.scope, d.rollout_completed_at AS cutover_at
    FROM deployments d JOIN apps a ON a.id = d.app_id
    WHERE d.id = sqlc.arg(target_id)::uuid AND a.id = sqlc.arg(app_id)::uuid
      AND a.account_id = sqlc.arg(account_id)::uuid AND d.status = 'live'
      AND d.traffic_percent = 100 AND d.deleted_at IS NULL
      AND d.rollout_completed_at BETWEEN sqlc.arg(checked_at)::timestamptz - interval '90 minutes'
          AND sqlc.arg(checked_at)::timestamptz
      AND EXISTS (
          SELECT 1 FROM route_regression_evidence e
          WHERE e.app_id = a.id AND e.account_id = a.account_id
            AND (e.body->'rollback'->>'status' = 'waiting' OR e.body->'rollback'->>'follow_up_pending' = 'true'
                 OR (NOT (e.body ? 'rollback') AND e.body->>'deployment_id' <> d.id::text
                     AND COALESCE(e.body->'updates'->-1->'incident'->>'status', e.body->'first'->'incident'->>'status') = 'open'))
      )
), operations AS (
    SELECT r.id, r.from_deployment_id, t.cutover_at
    FROM target t JOIN deployment_rollbacks r ON r.target_deployment_id = t.id
        AND (r.scope = t.scope OR (r.scope IN ('default', 'production') AND t.scope IN ('default', 'production')))
    WHERE r.app_id = sqlc.arg(app_id)::uuid AND r.account_id = sqlc.arg(account_id)::uuid
      AND r.status = 'complete' AND r.finished_at = t.cutover_at AND r.from_deployment_id <> t.id
    UNION ALL
    SELECT o.id, o.current_deployment_id, t.cutover_at
    FROM target t JOIN deployment_rollback_operations o ON o.target_deployment_id = t.id
        AND (o.scope = t.scope OR (o.scope IN ('default', 'production') AND t.scope IN ('default', 'production')))
    WHERE o.app_id = sqlc.arg(app_id)::uuid AND o.status = 'complete'
      AND (
        (o.receipt->>'completed_at')::timestamptz = t.cutover_at
        OR (
          o.updated_at >= t.cutover_at AND o.updated_at <= t.cutover_at + interval '2 minutes'
          AND (o.receipt->>'completed_at')::timestamptz BETWEEN t.cutover_at - interval '5 seconds'
              AND t.cutover_at + interval '5 seconds'
        )
      )
)
SELECT id::text AS operation_id, from_deployment_id::text AS from_deployment_id, cutover_at
FROM operations ORDER BY id LIMIT 1;

-- name: ListRouteRegressionRollbackEvidence :many
SELECT id, body FROM route_regression_evidence
WHERE app_id = sqlc.arg(app_id)::uuid AND account_id = sqlc.arg(account_id)::uuid
  AND (
    body->'rollback'->>'status' = 'waiting'
    OR body->'rollback'->>'follow_up_pending' = 'true'
    OR (
      sqlc.arg(from_deployment_id)::text <> ''
      AND body->>'deployment_id' = sqlc.arg(from_deployment_id)::text
      AND NOT (body ? 'rollback')
      AND (NOT (body ? 'superseded_at') OR body->>'superseded_by_deployment_id' = sqlc.arg(target_deployment_id)::text)
      AND (body->'first'->'incident'->'current'->>'until')::timestamptz <= sqlc.arg(cutover_at)::timestamptz
      AND COALESCE(body->'updates'->-1->'incident'->>'status', body->'first'->'incident'->>'status') = 'open'
    )
  )
ORDER BY saved_at DESC, id LIMIT 50;

-- name: ListWorkspaceRouteRegressionHistory :many
-- Both IDs in each scope row come from app-level authorization. The
-- history uses retained comparisons and never scans request telemetry.
WITH scope AS (
    SELECT unnest(sqlc.arg(app_ids)::uuid[]) AS app_id, unnest(sqlc.arg(account_ids)::uuid[]) AS account_id
), saved AS (
    SELECT e.id, e.app_id, e.saved_at, e.body->>'deployment_id' AS deployment_id,
           e.body->'first'->'incident' AS opening,
           COALESCE(e.body->'updates'->-1->'incident', e.body->'first'->'incident') AS latest,
           e.body->'rollback' AS rollback, e.body ? 'superseded_at' AS superseded,
           (e.body->'customer_impact') - 'customers' AS customer_impact,
           e.body->>'superseded_by_deployment_id' AS superseding_deployment
    FROM scope s JOIN route_regression_evidence e ON e.app_id = s.app_id AND e.account_id = s.account_id
), classified AS (
    SELECT *, COALESCE(rollback->>'status', CASE WHEN superseded THEN 'superseded' ELSE latest->>'status' END) AS outcome
    FROM saved
    WHERE (sqlc.arg(route_search)::text = '' OR strpos(lower((opening->>'method') || ' ' || (opening->>'path')), lower(sqlc.arg(route_search)::text)) > 0)
      AND (sqlc.arg(release_prefix)::text = '' OR starts_with(deployment_id, sqlc.arg(release_prefix)::text)
          OR starts_with(opening->>'baseline_deployment_id', sqlc.arg(release_prefix)::text)
          OR starts_with(rollback->>'deployment_id', sqlc.arg(release_prefix)::text)
          OR starts_with(superseding_deployment, sqlc.arg(release_prefix)::text))
)
SELECT app_id::text AS app_id, deployment_id::text, outcome::text, saved_at,
       (CASE WHEN outcome IN ('open', 'waiting', 'still_regressed') THEN latest ELSE opening END)::jsonb AS incident,
       rollback::jsonb AS rollback, customer_impact::jsonb AS customer_impact
FROM classified
WHERE (sqlc.arg(affected_release)::text = '' OR deployment_id = sqlc.arg(affected_release)::text)
  AND outcome IN ('open', 'waiting', 'still_regressed', 'recovered', 'inconclusive', 'superseded')
  AND (sqlc.arg(outcome_filter)::text = '' OR outcome = sqlc.arg(outcome_filter)::text)
ORDER BY (outcome IN ('open', 'waiting', 'still_regressed')
             OR COALESCE(rollback->>'follow_up_pending', '') = 'true') DESC,
         (CASE WHEN outcome = 'still_regressed' THEN rollback->'comparison'->'impact'->>'excess_min'
               WHEN outcome IN ('open', 'waiting') OR rollback->>'follow_up_pending' = 'true' THEN latest->>'excess_min' END)::double precision DESC NULLS LAST,
         saved_at DESC, id DESC
LIMIT 26 OFFSET sqlc.arg(row_offset)::int;

-- name: RouteRegressionCustomerSamples :many
-- Compare exactly the request population saved by the route evaluator.
-- Identity ownership is checked from the ID recorded with each request.
WITH windows AS (
    SELECT (value->>'key')::int AS window_key, (value->>'deployment_id')::uuid AS deployment_id,
           (value->>'from')::timestamptz AS start_at, (value->>'until')::timestamptz AS end_at,
           (value->>'route')::text AS route, (value->>'method')::text AS method,
           (value->>'budget_ms')::int AS budget_ms, (value->>'ambiguous_upper')::int AS ambiguous_upper
    FROM jsonb_array_elements(sqlc.arg(windows)::jsonb)
), sampled AS MATERIALIZED (
    SELECT w.window_key, t.count, (t.latency_ms > w.budget_ms)::boolean AS over_budget,
           (t.latency_ms > w.budget_ms AND t.latency_ms <> w.ambiguous_upper)::boolean AS definite,
           t.platform_tenant_id, t.consumer_id
    FROM windows w JOIN request_telemetry t
        ON t.app_id = sqlc.arg(app_id)::uuid AND t.account_id = sqlc.arg(account_id)::uuid
        AND t.deployment_id = w.deployment_id AND t.route = w.route AND t.method = w.method
        AND t.received_at >= w.start_at AND t.received_at < w.end_at
        AND NOT t.platform_refusal AND NOT t.deployment_pinned AND NOT t.long_lived
    LIMIT 50001
), grouped AS (
    SELECT s.window_key, s.count, s.over_budget, s.definite,
           COALESCE(tenant.id::text, consumer.id::text, '')::text AS customer_id
    FROM sampled s
    LEFT JOIN platform_tenants tenant ON sqlc.arg(group_by)::text = 'tenant'
        AND tenant.id = s.platform_tenant_id AND tenant.account_id = sqlc.arg(account_id)::uuid
    LEFT JOIN api_consumers consumer ON sqlc.arg(group_by)::text = 'consumer'
        AND consumer.id = s.consumer_id AND consumer.account_id = sqlc.arg(account_id)::uuid
        AND consumer.app_id = sqlc.arg(app_id)::uuid
    WHERE (SELECT count(*) <= 50000 FROM sampled)
)
SELECT window_key::int, customer_id::text,
       SUM(count)::bigint AS requests,
       COALESCE(SUM(count) FILTER (WHERE definite), 0)::bigint AS breach_min,
       COALESCE(SUM(count) FILTER (WHERE over_budget), 0)::bigint AS breach_max
FROM grouped GROUP BY window_key, customer_id;
