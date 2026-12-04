-- name: ListScopedObservedRoutes :many
WITH routes AS (
  SELECT DISTINCT (CASE WHEN t.route IN ('__route_other__', t.method || ' __route_other__') THEN '__route_other__'
    WHEN starts_with(t.route, t.method || ' ') THEN t.route ELSE t.method || ' ' || t.route END)::text AS route
  FROM request_telemetry t JOIN deployments d ON d.id=t.deployment_id AND d.app_id=t.app_id
  JOIN apps a ON a.id=d.app_id AND a.account_id=t.account_id
  LEFT JOIN project_environments e ON e.id=nullif(sqlc.arg(environment_id)::text,'')::uuid
    AND e.account_id=a.account_id AND e.project_id=a.project_id AND e.slug=sqlc.arg(scope)
  WHERE a.id=sqlc.arg(app_id) AND a.account_id=sqlc.arg(account_id) AND a.status<>'deleted'
  AND (d.scope=sqlc.arg(scope) OR (sqlc.arg(scope)='production' AND d.scope='default'))
  AND (sqlc.arg(scope)='default' OR (e.id IS NOT NULL AND (
       d.scope='default' OR (d.created_at>=e.created_at AND t.received_at>=e.created_at AND NOT EXISTS (
         SELECT 1 FROM project_environment_workload_deployment_specs ds
         JOIN project_environment_workload_specs spec ON spec.id=ds.spec_id
         WHERE ds.deployment_id=d.id AND spec.app_id=d.app_id AND spec.environment_id<>e.id
       ))
  )))
  AND t.received_at>=sqlc.arg(since) AND t.received_at<=sqlc.arg(until) AND t.route<>'' AND t.method<>''
)
SELECT route FROM routes ORDER BY (route='__route_other__') DESC, route LIMIT sqlc.arg(row_limit);

-- name: ReadRouteTraffic :one
-- Counts are weighted by collapsed telemetry rows, as in request analytics.
WITH route_rows AS (
  SELECT t.latency_ms, t.count, t.status, t.received_at,
         CASE WHEN sqlc.arg(scope)::text='' THEN true
              WHEN d.id IS NULL THEN NULL
              WHEN d.scope<>sqlc.arg(scope)::text AND NOT (sqlc.arg(scope)::text='production' AND d.scope='default') THEN false
              WHEN sqlc.arg(scope)::text='default' THEN true
              WHEN e.id IS NULL THEN NULL
              -- The production environment also includes its historical default lane.
              WHEN d.scope='default' THEN true
              WHEN t.received_at<e.created_at THEN false
              WHEN owner.environment_id<>e.id THEN false
              WHEN spec.environment_id IS NOT NULL THEN spec.environment_id=e.id
              WHEN EXISTS (
                SELECT 1 FROM project_release_activation_receipts r
                WHERE r.deployment_id=d.id AND r.project_id=e.project_id AND r.environment=e.slug AND r.recorded_at>=e.created_at
              ) OR EXISTS (
                SELECT 1 FROM project_release_sets rs JOIN project_release_members member ON member.release_id=rs.id
                WHERE rs.project_id=e.project_id AND rs.account_id=e.account_id AND rs.environment_slug=e.slug
                  AND rs.active AND member.app_id=a.id AND member.deployment_id=d.id
              ) THEN true
              -- A pre-existing deployment needs a current pin or graph association.
              WHEN d.created_at<e.created_at THEN false
              WHEN e.slug<>'production' AND owner.deployment_id IS NULL AND ds.deployment_id IS NULL THEN true
              ELSE NULL END AS in_scope
  FROM request_telemetry t
  LEFT JOIN deployments d ON sqlc.arg(scope)::text<>'' AND d.id=t.deployment_id AND d.app_id=t.app_id
  LEFT JOIN apps a ON a.id=d.app_id AND a.account_id=t.account_id
  LEFT JOIN project_environments e ON e.id=nullif(sqlc.arg(environment_id)::text,'')::uuid
    AND e.project_id=a.project_id AND e.account_id=a.account_id AND e.slug=sqlc.arg(scope)::text
  LEFT JOIN deployment_runtime_environment_owners owner ON owner.deployment_id=d.id AND e.id IS NOT NULL
  LEFT JOIN project_environment_workload_deployment_specs ds ON ds.deployment_id=d.id AND e.id IS NOT NULL
  LEFT JOIN project_environment_workload_specs spec ON spec.id=ds.spec_id AND spec.app_id=d.app_id
  WHERE t.account_id=sqlc.arg(account_id) AND t.app_id=sqlc.arg(app_id)
  AND (sqlc.narg(deployment_id)::uuid IS NULL OR t.deployment_id=sqlc.narg(deployment_id)::uuid OR t.deployment_id IS NULL)
  AND t.method=sqlc.arg(method)::text
  AND t.route IN (sqlc.arg(path)::text, t.method || ' ' || sqlc.arg(path)::text)
  AND t.received_at>=sqlc.arg(window_from) AND t.received_at<sqlc.arg(window_until)
), latencies AS (
  SELECT latency_ms, coalesce(sum(count) FILTER (WHERE in_scope),0)::bigint AS requests,
         sum(count) FILTER (WHERE in_scope AND status >= 400)::bigint AS errors,
         max(received_at) FILTER (WHERE in_scope) AS last_received,
         bool_or(in_scope IS NULL) AS ambiguous_scope
  FROM route_rows GROUP BY latency_ms
), ranked AS (
  SELECT *, sum(requests) OVER (ORDER BY latency_ms) AS cumulative,
            sum(requests) OVER () AS total
  FROM latencies
)
SELECT coalesce(sum(requests),0)::bigint AS requests,
       coalesce(sum(errors),0)::bigint AS error_requests,
       coalesce(min(latency_ms) FILTER (WHERE requests > 0 AND cumulative >= total * 0.95),0)::int AS p95_ms,
       max(last_received)::timestamptz AS last_observed_at,
       coalesce(bool_or(ambiguous_scope),false)::boolean AS ambiguous_scope
FROM ranked;

-- name: ListRouteTrafficReleases :many
-- Weighted traffic and project graph receipts both retain the original handoff.
WITH releases AS (
  SELECT d.id, d.scope, d.revision, d.commit_sha, d.status, d.traffic_percent,
         coalesce(least(f.recorded_at, graph.recorded_at),
                  CASE WHEN d.rollout_started_at<sqlc.arg(window_until)::timestamptz THEN d.rollout_started_at END,
                  CASE WHEN d.promoted_at<sqlc.arg(window_until)::timestamptz THEN d.promoted_at END,
                  d.created_at)::timestamptz AS marker_at,
         (CASE WHEN graph.recorded_at IS NOT NULL AND (f.recorded_at IS NULL OR graph.recorded_at < f.recorded_at) THEN 'promoted'
               WHEN f.recorded_at IS NOT NULL THEN
                 CASE WHEN f.entered_at_full_traffic THEN 'promoted' ELSE 'rollout_started' END
               WHEN d.rollout_started_at<sqlc.arg(window_until)::timestamptz THEN 'rollout_started'
               WHEN d.promoted_at<sqlc.arg(window_until)::timestamptz THEN 'promoted'
               ELSE 'created' END)::text AS marker_kind,
         (d.id IN (sqlc.arg(baseline_id)::uuid, sqlc.arg(candidate_id)::uuid)) AS selected,
         active_graph.serving AS graph_serving
  FROM deployments d JOIN apps a ON a.id=d.app_id
  LEFT JOIN deployment_first_traffic f ON f.deployment_id=d.id
  LEFT JOIN project_environments e ON e.project_id=a.project_id AND e.account_id=a.account_id
    AND e.slug=CASE WHEN sqlc.arg(scope)::text='default' THEN 'production' ELSE sqlc.arg(scope)::text END
    AND (sqlc.arg(environment_id)::uuid IS NULL OR e.id=sqlc.arg(environment_id)::uuid)
  LEFT JOIN deployment_runtime_environment_owners owner ON owner.deployment_id=d.id AND e.id IS NOT NULL
  LEFT JOIN project_environment_workload_deployment_specs ds ON ds.deployment_id=d.id AND e.id IS NOT NULL
  LEFT JOIN project_environment_workload_specs spec ON spec.id=ds.spec_id AND spec.app_id=d.app_id
  LEFT JOIN LATERAL (
    SELECT min(r.recorded_at) AS recorded_at
    FROM project_release_activation_receipts r
    WHERE r.deployment_id=d.id AND r.project_id=e.project_id AND r.environment=e.slug AND r.recorded_at>=e.created_at
  ) graph ON true
  CROSS JOIN LATERAL (
    SELECT EXISTS (
      SELECT 1 FROM project_release_sets rs JOIN project_release_members member ON member.release_id=rs.id
      WHERE rs.project_id=e.project_id AND rs.account_id=e.account_id AND rs.environment_slug=e.slug
        AND rs.active AND member.app_id=a.id AND member.deployment_id=d.id
    ) AS serving
  ) active_graph
  WHERE a.id=sqlc.arg(app_id)::uuid AND a.account_id=sqlc.arg(account_id)::uuid AND a.status<>'deleted'
  AND d.deleted_at IS NULL
  AND (f.deployment_id IS NOT NULL OR graph.recorded_at IS NOT NULL OR d.status IN ('live', 'superseded')
       OR d.promoted_at IS NOT NULL OR d.rollout_started_at IS NOT NULL)
  AND (d.scope=sqlc.arg(scope)::text OR (sqlc.arg(scope)::text='production' AND d.scope='default'))
  AND (d.scope='default' OR (e.id IS NOT NULL
    AND (owner.deployment_id IS NULL OR owner.environment_id=e.id)
    AND (spec.environment_id IS NULL OR spec.environment_id=e.id)
    AND (graph.recorded_at IS NOT NULL OR active_graph.serving OR spec.environment_id=e.id
      OR (e.slug<>'production' AND owner.deployment_id IS NULL AND ds.deployment_id IS NULL AND d.created_at>=e.created_at)
    )))
)
SELECT id::text AS id, scope, revision, commit_sha, status, traffic_percent, marker_at, marker_kind
FROM releases
WHERE selected OR marker_at<sqlc.arg(window_until)::timestamptz OR graph_serving OR (status='live' AND traffic_percent>0)
ORDER BY selected DESC, graph_serving DESC, (status='live' AND traffic_percent>0) DESC, marker_at DESC, id DESC
LIMIT 51;

-- name: ReadRouteReleaseOverlap :many
-- Build the verdict from complete UTC minutes in which both cohorts had
-- attributed requests. Deployment rollout timestamps can change on rollback.
-- The staged raw slice also detects unassigned traffic.
WITH exact AS (
  SELECT t.deployment_id, t.latency_ms, t.status, t.count,
         d.created_at AS deployment_created_at, d.id IS NULL AS unassigned,
         date_bin('1 minute', t.received_at, '2000-01-01 00:00:00+00'::timestamptz) AS bucket
  FROM request_telemetry t
  LEFT JOIN deployments d ON d.id=t.deployment_id AND d.app_id=t.app_id
  WHERE t.account_id=sqlc.arg(account_id)::uuid AND t.app_id=sqlc.arg(app_id)::uuid
    AND (t.deployment_id IN (sqlc.arg(baseline_id)::uuid, sqlc.arg(candidate_id)::uuid) OR d.id IS NULL)
    AND t.method=sqlc.arg(method)::text
    AND t.route IN (sqlc.arg(path)::text, t.method || ' ' || sqlc.arg(path)::text)
    AND t.received_at>=sqlc.arg(window_from)::timestamptz
    AND t.received_at<sqlc.arg(window_until)::timestamptz AND t.count>0
), attributed AS (
  SELECT deployment_id, latency_ms, status, count, bucket FROM exact
  WHERE NOT unassigned AND bucket>=deployment_created_at
), shared AS (
  SELECT bucket FROM attributed GROUP BY bucket HAVING count(DISTINCT deployment_id)=2
), latencies AS (
  SELECT a.deployment_id, a.latency_ms, sum(a.count)::bigint AS requests,
         coalesce(sum(a.count) FILTER (WHERE a.status BETWEEN 500 AND 599),0)::bigint AS errors
  FROM attributed a JOIN shared USING (bucket)
  GROUP BY a.deployment_id,a.latency_ms
), ranked AS (
  SELECT *, sum(requests) OVER (PARTITION BY deployment_id ORDER BY latency_ms) AS cumulative,
            sum(requests) OVER (PARTITION BY deployment_id) AS total
  FROM latencies
), coverage AS (
  SELECT count(*)::bigint AS shared_minutes, min(bucket)::timestamptz AS shared_from,
         (max(bucket) + interval '1 minute')::timestamptz AS shared_until,
         EXISTS (SELECT 1 FROM exact JOIN shared USING (bucket) WHERE unassigned) AS unattributed
  FROM shared
)
SELECT deployment_id::text AS deployment_id,
       sum(requests)::bigint AS requests, sum(errors)::bigint AS server_errors,
       min(latency_ms) FILTER (WHERE cumulative >= total * 0.95)::int AS p95_ms,
       shared_minutes,shared_from,shared_until,unattributed
FROM ranked CROSS JOIN coverage
GROUP BY deployment_id,shared_minutes,shared_from,shared_until,unattributed;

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
