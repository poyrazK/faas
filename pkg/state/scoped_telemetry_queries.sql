-- name: ListScopedObservedRoutes :many
-- Fetch one extra named route so callers can detect truncation. The fallback
-- label also represents unclassified requests and cannot establish overflow.
WITH observed AS (
  SELECT DISTINCT (CASE WHEN starts_with(t.route, t.method || ' ')
    THEN t.route ELSE t.method || ' ' || t.route END)::text AS route
  FROM request_telemetry t JOIN deployments d ON d.id=t.deployment_id AND d.app_id=t.app_id
  JOIN apps a ON a.id=d.app_id AND a.account_id=t.account_id
  WHERE a.id=sqlc.arg(app_id) AND a.account_id=sqlc.arg(account_id) AND a.status<>'deleted'
  AND t.received_at>=sqlc.arg(since) AND t.received_at<sqlc.arg(until)
  AND (
    (d.scope='default' AND (sqlc.arg(scope)::text='default' OR (
      sqlc.arg(scope)::text='production' AND t.received_at>=date_bin('1 minute',d.created_at,'epoch'::timestamptz)
      AND route_legacy_production_attribution(d.route_production_serving_gaps,d.serving_ended_at,t.admitted_minute,t.received_at)
    ))) OR (d.scope=sqlc.arg(scope)::text AND EXISTS (
      SELECT 1 FROM project_environment_workload_deployment_specs ds
      JOIN project_environment_workload_specs spec ON spec.id=ds.spec_id
      WHERE ds.deployment_id=d.id AND spec.app_id=d.app_id
        AND spec.environment_id=nullif(sqlc.arg(environment_id)::text,'')::uuid
    ))
  )
  AND t.route<>'' AND t.method<>''
  AND t.route NOT IN ('__route_other__', t.method || ' __route_other__')
)
SELECT route FROM observed ORDER BY route LIMIT sqlc.arg(row_limit);

-- name: ReadRouteTraffic :one
-- Counts are weighted by collapsed telemetry rows, as in request analytics.
WITH route_rows AS (
  SELECT t.latency_ms, t.count, t.status, t.received_at, t.long_lived,
         t.route IN ('__route_other__', t.method || ' __route_other__') AS fallback_route,
         (sqlc.narg(cohort_completed_until)::timestamptz IS NOT NULL AND t.admitted_minute IS NULL) AS missing_admission,
         CASE WHEN sqlc.arg(scope)::text='' THEN true
              WHEN d.id IS NULL THEN NULL
              -- Production used the legacy default scope before named cutover.
              -- Use deployment creation as the lower bound. Promotion to
              -- 100% can happen after a release has already served traffic.
              WHEN sqlc.arg(scope)::text='production' AND d.scope='default' THEN
                CASE WHEN t.received_at<date_bin('1 minute',d.created_at,'epoch'::timestamptz) THEN false
                     ELSE route_legacy_production_attribution(d.route_production_serving_gaps,d.serving_ended_at,t.admitted_minute,t.received_at) END
              WHEN d.scope<>sqlc.arg(scope)::text THEN false
              WHEN d.scope='default' THEN true
              WHEN EXISTS (
                SELECT 1 FROM project_environment_workload_deployment_specs ds
                JOIN project_environment_workload_specs spec ON spec.id=ds.spec_id
                WHERE ds.deployment_id=d.id AND spec.app_id=d.app_id
                AND spec.environment_id=nullif(sqlc.arg(environment_id)::text,'')::uuid
              ) THEN true
              ELSE NULL END AS in_scope
  FROM request_telemetry t
  LEFT JOIN deployments d ON sqlc.arg(scope)::text<>'' AND d.id=t.deployment_id AND d.app_id=t.app_id
  WHERE t.account_id=sqlc.arg(account_id) AND t.app_id=sqlc.arg(app_id)
  AND (sqlc.narg(deployment_id)::uuid IS NULL OR t.deployment_id IN (
    sqlc.narg(deployment_id)::uuid, '00000000-0000-0000-0000-000000000000'::uuid
  ))
  AND t.method=sqlc.arg(method)::text
  AND t.route IN (sqlc.arg(path)::text, t.method || ' ' || sqlc.arg(path)::text, '__route_other__', t.method || ' __route_other__')
  AND t.received_at>=sqlc.arg(window_from)
  AND t.received_at<coalesce(sqlc.narg(cohort_completed_until)::timestamptz,sqlc.arg(window_until)::timestamptz)
  AND (sqlc.narg(cohort_completed_until)::timestamptz IS NULL OR t.admitted_minute IS NULL
       OR (t.admitted_minute>=sqlc.arg(window_from) AND t.admitted_minute<sqlc.arg(window_until)))
), latencies AS (
  SELECT latency_ms, coalesce(sum(count) FILTER (WHERE in_scope AND NOT fallback_route),0)::bigint AS requests,
         coalesce(sum(count) FILTER (WHERE in_scope AND NOT fallback_route AND NOT long_lived),0)::bigint AS latency_requests,
         sum(count) FILTER (WHERE in_scope AND NOT fallback_route AND status >= 400)::bigint AS errors,
         max(received_at) FILTER (WHERE in_scope AND NOT fallback_route) AS last_received,
         bool_or(in_scope IS NULL) AS ambiguous_scope,
         bool_or(fallback_route AND in_scope IS DISTINCT FROM false) AS route_unknown,
         bool_or(in_scope AND missing_admission) AS admission_unknown
  FROM route_rows GROUP BY latency_ms
), ranked AS (
  SELECT *, sum(latency_requests) OVER (ORDER BY latency_ms) AS cumulative,
            sum(latency_requests) OVER () AS total
  FROM latencies
)
SELECT coalesce(sum(requests),0)::bigint AS requests,
       coalesce(sum(errors),0)::bigint AS error_requests,
       coalesce(sum(latency_requests),0)::bigint AS latency_requests,
       coalesce(min(latency_ms) FILTER (WHERE latency_requests > 0 AND cumulative >= total * 0.95),0)::int AS p95_ms,
       max(last_received)::timestamptz AS last_observed_at,
       coalesce(bool_or(ambiguous_scope),false)::boolean AS ambiguous_scope,
       coalesce(bool_or(route_unknown),false)::boolean AS route_unknown,
       coalesce(bool_or(admission_unknown),false)::boolean AS admission_unknown
FROM ranked;

-- name: ListRouteTrafficReleases :many
WITH releases AS (
  SELECT d.id, d.scope, d.revision, d.commit_sha, d.status, d.traffic_percent,
         d.created_at, coalesce(d.rollout_started_at, d.promoted_at, d.created_at)::timestamptz AS marker_at,
         (CASE WHEN d.rollout_started_at IS NOT NULL THEN 'rollout_started'
               WHEN d.promoted_at IS NOT NULL THEN 'promoted' ELSE 'created' END)::text AS marker_kind,
         (d.id IN (sqlc.arg(baseline_id)::uuid, sqlc.arg(candidate_id)::uuid)) AS selected
  FROM deployments d JOIN apps a ON a.id=d.app_id
  WHERE a.id=sqlc.arg(app_id)::uuid AND a.account_id=sqlc.arg(account_id)::uuid AND a.status<>'deleted'
  -- A selected historical baseline can still have retained comparison
  -- evidence after it is cleared from deployment history.
  AND (d.deleted_at IS NULL OR d.id=sqlc.arg(baseline_id)::uuid)
  AND (d.status IN ('live', 'superseded') OR d.promoted_at IS NOT NULL OR d.rollout_started_at IS NOT NULL)
  AND (d.scope=sqlc.arg(scope)::text OR (sqlc.arg(scope)::text='production' AND d.scope='default'))
  AND (d.scope='default' OR EXISTS (
    SELECT 1 FROM project_environment_workload_deployment_specs ds
    JOIN project_environment_workload_specs spec ON spec.id=ds.spec_id
    WHERE ds.deployment_id=d.id AND spec.app_id=d.app_id
    AND spec.environment_id=sqlc.arg(environment_id)::uuid
  ))
)
SELECT id::text AS id, scope, revision, commit_sha, status, traffic_percent, marker_at, marker_kind
FROM releases
WHERE selected OR marker_at<sqlc.arg(window_until)::timestamptz OR (status='live' AND traffic_percent>0)
ORDER BY selected DESC NULLS LAST, (status='live' AND traffic_percent>0) DESC, marker_at DESC, id DESC
LIMIT 51;

-- name: ReadRouteReleaseOverlap :many
-- Each requested route has its own shared UTC minutes. Keep route identity
-- through the latency and coverage aggregates so unrelated traffic cannot
-- supply evidence for a budget.
WITH routes AS (
  SELECT m.method, p.path, m.route_ordinal
  FROM unnest(sqlc.arg(methods)::text[]) WITH ORDINALITY AS m(method,route_ordinal)
  JOIN unnest(sqlc.arg(paths)::text[]) WITH ORDINALITY AS p(path,path_ordinal) ON p.path_ordinal=m.route_ordinal
), scoped_telemetry AS NOT MATERIALIZED (
  SELECT t.method, t.route, t.deployment_id, t.latency_ms, t.status, t.count, t.admitted_minute, t.received_at, t.long_lived,
         CASE WHEN sqlc.arg(scope)::text='production' AND d.scope='default' THEN
           CASE WHEN t.received_at<date_bin('1 minute',d.created_at,'epoch'::timestamptz) THEN false
                ELSE route_legacy_production_attribution(d.route_production_serving_gaps,d.serving_ended_at,t.admitted_minute,t.received_at) END
           ELSE true END AS in_scope
  FROM request_telemetry t
  LEFT JOIN deployments d ON d.id=t.deployment_id AND d.app_id=t.app_id
  WHERE t.account_id=sqlc.arg(account_id)::uuid AND t.app_id=sqlc.arg(app_id)::uuid
    AND t.deployment_id IN (sqlc.arg(baseline_id)::uuid, sqlc.arg(candidate_id)::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
    AND t.received_at>=sqlc.arg(window_from)::timestamptz
    AND t.received_at<sqlc.arg(completion_until)::timestamptz AND t.count>0
    AND (t.admitted_minute IS NULL OR (t.admitted_minute>=sqlc.arg(window_from)::timestamptz
      AND t.admitted_minute<sqlc.arg(window_until)::timestamptz))
    AND NOT t.deployment_pinned AND NOT t.platform_refusal
), telemetry AS NOT MATERIALIZED (
  SELECT * FROM scoped_telemetry WHERE in_scope IS DISTINCT FROM false
), exact AS (
  -- The gateway stores missing attribution as the zero UUID.
  SELECT r.route_ordinal, nullif(t.deployment_id, '00000000-0000-0000-0000-000000000000'::uuid) AS deployment_id,
         t.latency_ms, t.status, t.count, t.admitted_minute, t.long_lived, t.in_scope,
         coalesce(t.admitted_minute,date_bin('1 minute',t.received_at,'epoch'::timestamptz)) AS bucket
  FROM routes r
  JOIN telemetry t ON t.method=r.method AND t.route IN (r.path, r.method || ' ' || r.path)
), attributed AS (
  SELECT e.* FROM exact e JOIN deployments d ON d.id=e.deployment_id AND d.app_id=sqlc.arg(app_id)::uuid
  WHERE e.in_scope AND e.bucket>=date_bin('1 minute',d.created_at,'epoch'::timestamptz)
    AND e.bucket<sqlc.arg(window_until)::timestamptz
), shared AS (
  SELECT route_ordinal, bucket, sum(count)::numeric AS minute_requests,
         sum(count) FILTER (WHERE NOT long_lived)::numeric AS minute_latency_requests,
         count(DISTINCT deployment_id) FILTER (WHERE NOT long_lived)=2 AS latency_shared
  FROM attributed GROUP BY route_ordinal, bucket HAVING count(DISTINCT deployment_id)=2
), weighted AS (
  -- Each signal gives both releases the same traffic mix across its shared
  -- minutes. Session outcomes count toward the error rate.
  SELECT a.*, s.minute_requests
    / sum(a.count) OVER cohort AS request_weight,
    CASE WHEN s.latency_shared AND NOT a.long_lived THEN
      s.minute_latency_requests / sum(a.count) FILTER (WHERE NOT a.long_lived) OVER cohort
    END AS latency_weight
  FROM attributed a JOIN shared s USING (route_ordinal,bucket)
  WINDOW cohort AS (PARTITION BY a.route_ordinal,a.bucket,a.deployment_id)
), latencies AS (
  SELECT route_ordinal,deployment_id,latency_ms,sum(count)::bigint AS requests,
         sum(count * request_weight) AS weighted_requests,
         coalesce(sum(count * request_weight) FILTER (WHERE status BETWEEN 500 AND 599),0) AS weighted_errors,
         max(request_weight) AS max_request_weight,
         sum(count) FILTER (WHERE latency_weight IS NOT NULL) AS latency_requests,
         sum(count * latency_weight) AS weighted_latency_requests,
         max(latency_weight) AS max_latency_weight
  FROM weighted GROUP BY route_ordinal,deployment_id,latency_ms
), ranked AS (
  SELECT *, sum(weighted_latency_requests) OVER (PARTITION BY route_ordinal,deployment_id ORDER BY latency_ms) AS cumulative,
            sum(weighted_latency_requests) OVER (PARTITION BY route_ordinal,deployment_id) AS latency_total
  FROM latencies
), shared_bounds AS (
  SELECT s.route_ordinal, count(*)::bigint AS shared_minutes,
         count(*) FILTER (WHERE s.latency_shared)::bigint AS latency_shared_minutes, min(s.bucket)::timestamptz AS shared_from,
         (max(s.bucket) + interval '1 minute')::timestamptz AS shared_until
  FROM shared s GROUP BY s.route_ordinal
), signals AS (
  SELECT false AS latency_only UNION ALL SELECT true AS latency_only
), scope_gaps AS MATERIALIZED (
  SELECT DISTINCT method, route, long_lived FROM telemetry WHERE in_scope IS NULL
), fallback_minutes AS (
  -- Group unclassified traffic once per signal. A missing minute or
  -- deployment, or traffic from both releases, leaves every route for
  -- that method uncertain. A known release needs an opposing sample.
  SELECT t.method, t.admitted_minute AS bucket, signal.latency_only,
         min(t.deployment_id::text)::uuid AS deployment_id,
         (t.admitted_minute IS NULL
           OR bool_or(t.deployment_id='00000000-0000-0000-0000-000000000000'::uuid)
           OR count(DISTINCT t.deployment_id)>1) AS ambiguous
  FROM telemetry t CROSS JOIN signals signal
  WHERE t.route IN ('__route_other__', t.method || ' __route_other__')
    AND (NOT signal.latency_only OR NOT t.long_lived)
  GROUP BY t.method, t.admitted_minute, signal.latency_only
), fallback_route_gaps AS (
  SELECT r.route_ordinal, f.latency_only
  FROM routes r JOIN (
    SELECT DISTINCT method, latency_only FROM fallback_minutes WHERE ambiguous
  ) f USING (method)
  UNION
  SELECT e.route_ordinal, f.latency_only
  FROM exact e JOIN routes r USING (route_ordinal)
  JOIN fallback_minutes f ON f.method=r.method AND f.bucket=e.bucket
  WHERE NOT f.ambiguous AND e.deployment_id IS DISTINCT FROM f.deployment_id
    AND (NOT f.latency_only OR NOT e.long_lived)
), coverage AS (
  SELECT r.route_ordinal, signal.latency_only,
         -- The cutover minute may contain completions from either lane.
         EXISTS (
           SELECT 1 FROM scope_gaps t WHERE t.method=r.method
             AND t.route IN (r.path,r.method || ' ' || r.path,'__route_other__',r.method || ' __route_other__')
             AND (NOT signal.latency_only OR NOT t.long_lived)
         ) AS ambiguous_scope,
         -- Unattributed requests can make an additional minute shared.
         EXISTS (
           SELECT 1 FROM exact e WHERE e.route_ordinal=r.route_ordinal
             AND e.deployment_id IS NULL AND e.admitted_minute IS NOT NULL
             AND (NOT signal.latency_only OR NOT e.long_lived)
             AND e.bucket >= (
               SELECT max(date_bin('1 minute',d.created_at,'epoch'::timestamptz))
               FROM deployments d
               WHERE d.app_id=sqlc.arg(app_id)::uuid AND d.id IN (sqlc.arg(baseline_id)::uuid, sqlc.arg(candidate_id)::uuid)
             )
           GROUP BY e.bucket
           HAVING sum(e.count)>1 OR EXISTS (
             SELECT 1 FROM attributed a WHERE a.route_ordinal=r.route_ordinal AND a.bucket=e.bucket
               AND (NOT signal.latency_only OR NOT a.long_lived)
           )
         ) AS unattributed,
         -- A late row without an admission timestamp can belong to a shared
         -- minute even if its deployment is also missing.
         EXISTS (SELECT 1 FROM exact e WHERE e.route_ordinal=r.route_ordinal
                 AND e.admitted_minute IS NULL AND (NOT signal.latency_only OR NOT e.long_lived)) AS admission_unknown,
         (f.route_ordinal IS NOT NULL)::boolean AS route_unknown
  FROM routes r CROSS JOIN signals signal
  LEFT JOIN fallback_route_gaps f ON f.route_ordinal=r.route_ordinal AND f.latency_only=signal.latency_only
)
SELECT ranked.route_ordinal::bigint AS route_ordinal, deployment_id::text AS deployment_id,
       sum(requests)::bigint AS requests,
       -- Count how many requests would be needed if each carried the largest weight.
       floor(round(sum(weighted_requests) / max(max_request_weight),12))::bigint AS weighted_sample_requests,
       round(100 * sum(weighted_errors) / sum(weighted_requests),12)::double precision AS server_error_rate_pct,
       coalesce(sum(latency_requests),0)::bigint AS latency_requests,
       coalesce(floor(round(sum(weighted_latency_requests) / max(max_latency_weight),12)),0)::bigint AS weighted_latency_sample_requests,
       coalesce(min(latency_ms) FILTER (WHERE weighted_latency_requests>0 AND round(cumulative / latency_total,12) >= 0.95),0)::int AS p95_ms,
       shared_minutes,latency_shared_minutes,shared_from,shared_until,
       reliability.unattributed, reliability.admission_unknown, reliability.route_unknown, reliability.ambiguous_scope,
       latency.unattributed AS latency_unattributed, latency.admission_unknown AS latency_admission_unknown,
       latency.route_unknown AS latency_route_unknown, latency.ambiguous_scope AS latency_ambiguous_scope
FROM ranked JOIN shared_bounds USING (route_ordinal)
JOIN coverage reliability ON reliability.route_ordinal=ranked.route_ordinal AND NOT reliability.latency_only
JOIN coverage latency ON latency.route_ordinal=ranked.route_ordinal AND latency.latency_only
GROUP BY ranked.route_ordinal,deployment_id,shared_minutes,latency_shared_minutes,shared_from,shared_until,
         reliability.unattributed,reliability.admission_unknown,reliability.route_unknown,reliability.ambiguous_scope,
         latency.unattributed,latency.admission_unknown,latency.route_unknown,latency.ambiguous_scope;

-- name: ReadRouteReleaseWindow :many
-- Use whole minutes of ordinary traffic attributed to both releases. Two
-- possible baselines are enough to report ambiguity without picking one.
-- An unknown admission minute cannot establish overlap. The verdict query
-- still reports missing admission evidence for the selected pair.
WITH candidate_minutes AS MATERIALIZED (
  SELECT DISTINCT t.admitted_minute AS bucket
  FROM request_telemetry t JOIN deployments c ON c.id=t.deployment_id AND c.app_id=t.app_id
  WHERE t.app_id=sqlc.arg(app_id)::uuid AND t.account_id=sqlc.arg(account_id)::uuid
    AND t.deployment_id=sqlc.arg(candidate_id)::uuid
    AND t.received_at>=sqlc.arg(window_from)::timestamptz AND t.received_at<sqlc.arg(completion_until)::timestamptz
    AND t.admitted_minute>=greatest(sqlc.arg(window_from)::timestamptz,date_bin('1 minute',c.created_at,'epoch'::timestamptz))
    AND t.admitted_minute<sqlc.arg(window_until)::timestamptz
    AND t.count>0 AND NOT t.deployment_pinned AND NOT t.platform_refusal
    AND (sqlc.arg(scope)::text<>'production' OR c.scope<>'default'
         OR route_legacy_production_attribution(c.route_production_serving_gaps,c.serving_ended_at,t.admitted_minute,t.received_at))
)
SELECT d.id::text AS baseline_id, min(m.bucket)::timestamptz AS window_from,
       (max(m.bucket) + interval '1 minute')::timestamptz AS window_until,
       count(DISTINCT m.bucket)::bigint AS shared_minutes
FROM request_telemetry t
JOIN candidate_minutes m ON m.bucket=t.admitted_minute
JOIN deployments d ON d.id=t.deployment_id AND d.app_id=t.app_id
WHERE t.app_id=sqlc.arg(app_id)::uuid AND t.account_id=sqlc.arg(account_id)::uuid
  AND t.received_at>=sqlc.arg(window_from)::timestamptz AND t.received_at<sqlc.arg(completion_until)::timestamptz
  AND t.count>0 AND NOT t.deployment_pinned AND NOT t.platform_refusal
  AND d.id<>sqlc.arg(candidate_id)::uuid
  AND d.id=coalesce(sqlc.narg(baseline_id)::uuid,d.id)
  AND (d.scope=sqlc.arg(scope)::text OR (sqlc.arg(scope)::text='production' AND d.scope='default'))
  -- Only count provable shared admission minutes across a legacy cutover.
  AND (sqlc.arg(scope)::text<>'production' OR d.scope<>'default'
       OR route_legacy_production_attribution(d.route_production_serving_gaps,d.serving_ended_at,t.admitted_minute,t.received_at))
  AND m.bucket>=date_bin('1 minute',d.created_at,'epoch'::timestamptz)
  AND (d.scope='default' OR EXISTS (
    SELECT 1 FROM project_environment_workload_deployment_specs ds
    JOIN project_environment_workload_specs spec ON spec.id=ds.spec_id
    WHERE ds.deployment_id=d.id AND spec.app_id=d.app_id
      AND spec.environment_id=nullif(sqlc.arg(environment_id)::text,'')::uuid
  ))
GROUP BY d.id
LIMIT 2;

-- name: InsertRouteReleaseVerdictSnapshot :one
WITH coverage AS MATERIALIZED (
 SELECT CASE WHEN sqlc.arg(require_current)::boolean THEN
  ARRAY(SELECT g.reason FROM request_analytics_coverage_gaps(ARRAY[sqlc.arg(app_id)::uuid],
   sqlc.arg(admission_until)::timestamptz, sqlc.arg(completion_until)::timestamptz,
   sqlc.arg(window_from)::timestamptz, false) g ORDER BY g.reason)
  = coalesce(sqlc.arg(expected_gaps)::text[],'{}'::text[])
 ELSE true END AS matches
), inserted AS (
 INSERT INTO route_release_verdict_snapshots(app_id,account_id,candidate_deployment_id,evidence_sha256,evidence)
 SELECT a.id,a.account_id,d.id,sqlc.arg(evidence_sha256),sqlc.arg(evidence)::jsonb
 FROM apps a JOIN deployments d ON d.app_id=a.id CROSS JOIN coverage
 WHERE a.id=sqlc.arg(app_id) AND a.account_id=sqlc.arg(account_id) AND a.status<>'deleted'
 AND d.id=sqlc.arg(candidate_deployment_id) AND d.deleted_at IS NULL AND coverage.matches
 ON CONFLICT(app_id,evidence_sha256) DO NOTHING
)
SELECT matches::boolean FROM coverage;

-- name: ReadRouteReleaseVerdictSnapshot :one
SELECT evidence_sha256,saved_at,evidence FROM route_release_verdict_snapshots
WHERE app_id=sqlc.arg(app_id) AND account_id=sqlc.arg(account_id) AND evidence_sha256=sqlc.arg(evidence_sha256);

-- name: ListRouteReleaseVerdictSnapshots :many
SELECT v.evidence_sha256,v.saved_at,v.evidence FROM route_release_verdict_snapshots v
WHERE v.app_id=sqlc.arg(app_id) AND v.account_id=sqlc.arg(account_id) AND v.candidate_deployment_id=sqlc.arg(candidate_deployment_id)
AND (sqlc.arg(before_digest)::text='' OR (v.saved_at,v.evidence_sha256) <
  (SELECT b.saved_at,b.evidence_sha256 FROM route_release_verdict_snapshots b
   WHERE b.app_id=v.app_id AND b.account_id=v.account_id AND b.candidate_deployment_id=v.candidate_deployment_id
   AND b.evidence_sha256=sqlc.arg(before_digest)::text))
ORDER BY v.saved_at DESC,v.evidence_sha256 DESC LIMIT sqlc.arg(row_limit);

-- name: InsertRouteReleaseReviewSnapshot :one
WITH coverage AS MATERIALIZED (
 SELECT CASE WHEN sqlc.arg(require_current)::boolean THEN
  ARRAY(SELECT g.reason FROM request_analytics_coverage_gaps(ARRAY[sqlc.arg(app_id)::uuid],
   sqlc.arg(admission_until)::timestamptz, sqlc.arg(completion_until)::timestamptz,
   sqlc.arg(window_from)::timestamptz, false) g ORDER BY g.reason)
  = coalesce(sqlc.arg(expected_gaps)::text[],'{}'::text[])
 ELSE true END AS matches
), inserted AS (
 INSERT INTO route_release_review_snapshots(app_id,account_id,candidate_deployment_id,scope,environment_id,evidence_sha256,evidence)
 SELECT a.id,a.account_id,d.id,sqlc.arg(scope),sqlc.narg(environment_id)::uuid,sqlc.arg(evidence_sha256),sqlc.arg(evidence)::jsonb
 FROM apps a JOIN deployments d ON d.app_id=a.id CROSS JOIN coverage
 WHERE a.id=sqlc.arg(app_id) AND a.account_id=sqlc.arg(account_id) AND a.status<>'deleted'
 AND d.id=sqlc.arg(candidate_deployment_id) AND d.deleted_at IS NULL AND coverage.matches
 ON CONFLICT(app_id,evidence_sha256) DO NOTHING
)
SELECT matches::boolean FROM coverage;

-- name: ReadRouteReleaseReviewSnapshot :one
SELECT evidence_sha256,saved_at,evidence FROM route_release_review_snapshots
WHERE app_id=sqlc.arg(app_id) AND account_id=sqlc.arg(account_id) AND evidence_sha256=sqlc.arg(evidence_sha256);

-- name: ListRouteReleaseReviewSnapshots :many
WITH scoped AS NOT MATERIALIZED (
  SELECT evidence_sha256,saved_at,evidence FROM route_release_review_snapshots
  WHERE app_id=sqlc.arg(app_id) AND account_id=sqlc.arg(account_id)
  AND candidate_deployment_id=sqlc.arg(candidate_deployment_id) AND scope=sqlc.arg(scope)
  AND environment_id IS NOT DISTINCT FROM sqlc.narg(environment_id)::uuid
)
SELECT v.evidence_sha256,v.saved_at,v.evidence FROM scoped v
WHERE sqlc.arg(before_digest)::text='' OR (v.saved_at,v.evidence_sha256) <
  (SELECT b.saved_at,b.evidence_sha256 FROM scoped b WHERE b.evidence_sha256=sqlc.arg(before_digest)::text)
ORDER BY v.saved_at DESC,v.evidence_sha256 DESC LIMIT sqlc.arg(row_limit);

-- name: ListScopedPendingRollbacks :many
SELECT r.receipt FROM deployment_rollback_operations r JOIN apps a ON a.id=r.app_id
WHERE a.id=sqlc.arg(app_id) AND a.account_id=sqlc.arg(account_id) AND a.status<>'deleted'
AND r.scope=sqlc.arg(scope) AND r.status NOT IN ('complete','failed')
ORDER BY r.updated_at DESC,r.id DESC LIMIT sqlc.arg(row_limit);

-- name: ScopedOpenMonitorIncident :one
SELECT i.id,i.deployment_id,i.opened_at FROM route_monitor_incidents i
JOIN apps a ON a.id=i.app_id AND a.account_id=i.account_id
JOIN deployments d ON d.id=i.deployment_id AND d.app_id=a.id
WHERE a.id=sqlc.arg(app_id) AND a.account_id=sqlc.arg(account_id) AND a.status<>'deleted'
AND d.scope=sqlc.arg(scope) AND i.status='open' ORDER BY i.opened_at DESC,i.id DESC LIMIT 1;

-- name: ListScopedPendingRestarts :many
SELECT (o.payload::jsonb->>'wake_id')::text AS wake_id,
 CASE o.state WHEN 'pending' THEN CASE WHEN o.attempts>0 THEN 'retrying' ELSE 'queued' END
 WHEN 'processing' THEN 'running' WHEN 'dead_letter' THEN 'failed' ELSE 'unknown' END::text AS status,
 o.attempts,CASE WHEN COALESCE(o.last_error,'')='' THEN ''
 WHEN position('reason=telemetry_missing' in o.last_error)>0 THEN 'telemetry_missing'
 WHEN position('reason=requests_active' in o.last_error)>0 THEN 'requests_active'
 WHEN position('reason=quiet_period_not_elapsed' in o.last_error)>0 THEN 'quiet_period_not_elapsed'
 WHEN position('app_startup_crash' in o.last_error) > 0 THEN 'app_startup_crash'
 ELSE 'restart_attempt_failed' END::text AS failure_reason,
 o.created_at AS requested_at,o.delivered_at AS completed_at
FROM notification_outbox o JOIN apps a ON a.id=sqlc.arg(app_id) AND a.account_id=sqlc.arg(account_id) AND a.status<>'deleted'
WHERE o.channel='runtime_config_restart' AND o.payload::jsonb->>'app_id'=a.id::text
AND COALESCE(o.payload::jsonb->>'wake_id','')<>'' AND o.payload::jsonb->>'scope'=sqlc.arg(scope)
AND o.state<>'delivered'
AND NOT EXISTS(SELECT 1 FROM notification_outbox newer WHERE newer.channel=o.channel
 AND newer.payload::jsonb->>'app_id'=o.payload::jsonb->>'app_id'
 AND newer.payload::jsonb->>'wake_id'=o.payload::jsonb->>'wake_id' AND newer.id>o.id)
ORDER BY o.created_at DESC,o.id DESC LIMIT sqlc.arg(row_limit);

-- name: ReadWorkerRolloutObservation :one
WITH candidate AS (
 SELECT d.id,d.app_id,d.scope,d.status FROM deployments d JOIN apps a ON a.id=d.app_id
 WHERE d.id=sqlc.arg(deployment_id) AND a.id=sqlc.arg(app_id) AND a.account_id=sqlc.arg(account_id) AND a.status<>'deleted'
), selected AS (
 SELECT d.id FROM deployments d JOIN candidate c ON c.app_id=d.app_id AND c.scope=d.scope
 WHERE d.status='live' ORDER BY d.created_at DESC,d.id DESC LIMIT 1
), residents AS (
 SELECT i.deployment_id,i.state FROM instances i JOIN deployments d ON d.id=i.deployment_id AND d.app_id=i.app_id
 JOIN candidate c ON c.app_id=d.app_id AND c.scope=d.scope
 WHERE i.mode='worker' AND i.state IN ('waking','cold_booting','running','draining','snapshotting','migrating','warm')
)
SELECT c.id::text AS deployment_id,c.scope,c.status,
 coalesce((SELECT id::text FROM selected),'')::text AS selected_deployment_id,
 (SELECT count(*) FROM residents WHERE deployment_id=c.id AND state='running')::bigint AS running,
 (SELECT count(*) FROM residents WHERE deployment_id=c.id AND state IN ('waking','cold_booting'))::bigint AS starting,
 (SELECT count(*) FROM residents WHERE deployment_id=c.id AND state='draining')::bigint AS draining,
 (SELECT count(*) FROM residents WHERE deployment_id<>c.id)::bigint AS retired_residents,
 (SELECT count(*) FROM residents WHERE deployment_id=c.id AND state IN ('snapshotting','migrating','warm'))::bigint AS other_residents
FROM candidate c;

-- name: ScopedRouteMonitorServingDeployments :many
SELECT d.id::text AS id,d.commit_sha,d.source_url,d.source_root,d.created_at,d.canary_step_started_at,d.rollout_completed_at,d.traffic_percent,d.canary_step,d.canary_total_steps,d.promoted_at
FROM deployments d JOIN apps a ON a.id=d.app_id
WHERE a.id=sqlc.arg(app_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.status<>'deleted'
AND d.status='live' AND d.deleted_at IS NULL AND d.traffic_percent>0
AND d.scope=sqlc.arg(scope)
AND (d.scope='default' OR EXISTS (
 SELECT 1 FROM project_environment_workload_deployment_specs ds
 JOIN project_environment_workload_specs spec ON spec.id=ds.spec_id
 JOIN project_environments e ON e.id=spec.environment_id
 WHERE ds.deployment_id=d.id AND spec.app_id=a.id AND e.project_id=a.project_id
 AND e.account_id=a.account_id AND e.slug=d.scope
)) ORDER BY d.id LIMIT 2;

-- name: ReadEnvironmentBudgetIdentity :one
SELECT e.id::text AS environment_id, e.project_id::text AS project_id
FROM project_environments e JOIN apps a ON a.project_id=e.project_id AND a.account_id=e.account_id
WHERE a.id=sqlc.arg(app_id)::uuid AND a.account_id=sqlc.arg(account_id)::uuid AND a.status<>'deleted' AND e.slug=sqlc.arg(scope)::text;

-- name: LockEnvironmentBudgetIdentity :one
SELECT e.id::text AS environment_id, e.project_id::text AS project_id
FROM project_environments e JOIN apps a ON a.project_id=e.project_id AND a.account_id=e.account_id
WHERE a.id=sqlc.arg(app_id)::uuid AND a.account_id=sqlc.arg(account_id)::uuid AND a.status<>'deleted' AND e.slug=sqlc.arg(scope)::text FOR SHARE OF e;

-- name: ReadEnvironmentRouteBudgets :one
SELECT to_jsonb(b) FROM app_environment_route_budgets b
WHERE b.app_id=sqlc.arg(app_id)::uuid AND b.account_id=sqlc.arg(account_id)::uuid AND b.scope=sqlc.arg(scope)::text
AND coalesce(b.environment_id::text,'')=sqlc.arg(environment_id)::text AND coalesce(b.project_id::text,'')=sqlc.arg(project_id)::text;

-- name: WriteEnvironmentRouteBudgets :exec
INSERT INTO app_environment_route_budgets(account_id,app_id,scope,project_id,environment_id,inherit,enabled,revision,routes)
VALUES(sqlc.arg(account_id)::uuid,sqlc.arg(app_id)::uuid,sqlc.arg(scope)::text,nullif(sqlc.arg(project_id)::text,'')::uuid,nullif(sqlc.arg(environment_id)::text,'')::uuid,sqlc.arg(inherit)::boolean,sqlc.arg(enabled)::boolean,sqlc.arg(revision)::bigint,sqlc.arg(routes)::jsonb)
ON CONFLICT(app_id,scope) DO UPDATE SET project_id=excluded.project_id,environment_id=excluded.environment_id,inherit=excluded.inherit,enabled=excluded.enabled,revision=excluded.revision,routes=excluded.routes,updated_at=clock_timestamp();

-- name: ReadEnvironmentBudgetReceipt :one
SELECT request_hash,response FROM environment_route_budget_receipts
WHERE account_id=sqlc.arg(account_id)::uuid AND request_id=sqlc.arg(request_id)::uuid;

-- name: WriteEnvironmentBudgetReceipt :exec
INSERT INTO environment_route_budget_receipts(account_id,request_id,app_id,request_hash,response)
VALUES(sqlc.arg(account_id)::uuid,sqlc.arg(request_id)::uuid,sqlc.arg(app_id)::uuid,sqlc.arg(request_hash)::text,sqlc.arg(response)::jsonb);

-- name: ReadEnvironmentBudgetReceiptForApp :one
SELECT request_hash,response FROM environment_route_budget_receipts
WHERE account_id=sqlc.arg(account_id)::uuid AND app_id=sqlc.arg(app_id)::uuid
AND request_id=sqlc.arg(request_id)::uuid;

-- name: ReadProjectCanaryForDeployment :one
SELECT c.policy, c.created_at, baseline.deployment_id::text AS baseline_deployment_id
FROM project_release_canaries c
JOIN project_release_members candidate ON candidate.release_id=(c.policy->>'candidate_release_id')::uuid
JOIN project_release_members baseline ON baseline.release_id=(c.policy->>'baseline_release_id')::uuid
 AND baseline.app_id=candidate.app_id AND baseline.deployment_id<>candidate.deployment_id
WHERE c.account_id=sqlc.arg(account_id)::uuid AND c.project_id=sqlc.arg(project_id)::uuid
 AND candidate.app_id=sqlc.arg(app_id)::uuid AND candidate.deployment_id=sqlc.arg(deployment_id)::uuid
ORDER BY c.created_at DESC,c.attempt_id DESC LIMIT 1;
