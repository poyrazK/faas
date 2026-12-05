-- name: ListScopedObservedRoutes :many
-- Fetch one extra named route so callers can detect truncation. The fallback
-- label also represents unclassified requests and cannot establish overflow.
-- App-wide labels can be reused across deployments. Only responses that
-- establish the route in this scope count toward the inventory.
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
    ))) OR (d.scope=sqlc.arg(scope)::text AND route_release_environment_attribution(
      d.id, nullif(sqlc.arg(environment_id)::text,'')::uuid, sqlc.arg(scope)::text, t.received_at
    ))
  )
  AND t.route<>'' AND t.method<>''
  AND t.route NOT IN ('__route_other__', t.method || ' __route_other__')
  AND NOT t.platform_refusal AND t.status NOT BETWEEN 400 AND 499
)
SELECT route FROM observed ORDER BY route LIMIT sqlc.arg(row_limit);

-- name: ReadRouteTraffic :one
-- Counts are weighted by collapsed telemetry rows, as in request analytics.
SELECT
 m.requests::bigint AS requests, m.error_requests::bigint AS error_requests, m.latency_requests::bigint AS latency_requests,
 m.p95_ms::int AS p95_ms, m.last_observed_at::timestamptz AS last_observed_at, m.ambiguous_scope::boolean AS ambiguous_scope,
 m.route_unknown::boolean AS route_unknown, m.admission_unknown::boolean AS admission_unknown, m.measurement_fingerprint::text AS measurement_fingerprint
FROM route_traffic_measurements(
 sqlc.arg(scope)::text, sqlc.arg(environment_id)::text, sqlc.arg(account_id)::uuid,
 sqlc.arg(app_id)::uuid, sqlc.narg(deployment_id)::uuid, sqlc.arg(method)::text,
 sqlc.arg(path)::text, sqlc.arg(window_from)::timestamptz, sqlc.arg(window_until)::timestamptz,
 sqlc.narg(cohort_completed_until)::timestamptz
) m;

-- name: RouteReleaseCandidateInEnvironment :one
SELECT EXISTS (
  SELECT 1 FROM deployments d
  WHERE d.id=sqlc.arg(deployment_id)::uuid AND d.app_id=sqlc.arg(app_id)::uuid
    AND d.scope=sqlc.arg(scope)::text
    AND route_release_environment_attribution(
      d.id, sqlc.arg(environment_id)::uuid, d.scope, statement_timestamp()
    ) IS TRUE
) AS eligible;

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
  AND (d.deleted_at IS NULL OR d.id=sqlc.arg(baseline_id)::uuid)
  AND (f.deployment_id IS NOT NULL OR graph.recorded_at IS NOT NULL OR d.status IN ('live', 'superseded')
       OR d.promoted_at IS NOT NULL OR d.rollout_started_at IS NOT NULL)
  AND (d.scope=sqlc.arg(scope)::text OR (sqlc.arg(scope)::text='production' AND d.scope='default'))
  AND (d.scope='default' OR route_release_environment_attribution(
    d.id, e.id, e.slug, statement_timestamp()
  ) IS TRUE)
)
SELECT id::text AS id, scope, revision, commit_sha, status, traffic_percent, marker_at, marker_kind
FROM releases
WHERE selected OR marker_at<sqlc.arg(window_until)::timestamptz OR graph_serving OR (status='live' AND traffic_percent>0)
ORDER BY selected DESC NULLS LAST, graph_serving DESC, (status='live' AND traffic_percent>0) DESC, marker_at DESC, id DESC
LIMIT 51;

-- name: ReadRouteReleaseOverlap :many
-- Each requested route has its own shared UTC minutes. Keep route identity
-- through the latency and coverage aggregates so unrelated traffic cannot
-- supply evidence for a budget.
SELECT
 m.route_ordinal::bigint AS route_ordinal, m.deployment_id::text AS deployment_id, m.requests::bigint AS requests,
 m.weighted_sample_requests::bigint AS weighted_sample_requests, m.server_error_rate_pct::double precision AS server_error_rate_pct, m.latency_requests::bigint AS latency_requests,
 m.weighted_latency_sample_requests::bigint AS weighted_latency_sample_requests, m.p95_ms::int AS p95_ms, m.shared_minutes::bigint AS shared_minutes,
 m.latency_shared_minutes::bigint AS latency_shared_minutes, m.shared_from::timestamptz AS shared_from, m.shared_until::timestamptz AS shared_until,
 m.unattributed::boolean AS unattributed, m.admission_unknown::boolean AS admission_unknown, m.route_unknown::boolean AS route_unknown,
 m.ambiguous_scope::boolean AS ambiguous_scope, m.latency_unattributed::boolean AS latency_unattributed, m.latency_admission_unknown::boolean AS latency_admission_unknown,
 m.latency_route_unknown::boolean AS latency_route_unknown, m.latency_ambiguous_scope::boolean AS latency_ambiguous_scope, m.measurement_fingerprint::text AS measurement_fingerprint
FROM route_release_overlap_measurements(
 sqlc.arg(methods)::text[], sqlc.arg(paths)::text[], sqlc.arg(scope)::text,
 sqlc.arg(account_id)::uuid, sqlc.arg(app_id)::uuid, sqlc.arg(baseline_id)::uuid,
 sqlc.arg(candidate_id)::uuid, sqlc.arg(window_from)::timestamptz, sqlc.arg(completion_until)::timestamptz,
 sqlc.arg(window_until)::timestamptz
) m;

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
    AND (c.scope IN ('', 'default') OR (c.scope=sqlc.arg(scope)::text AND route_release_environment_attribution(
      c.id, nullif(sqlc.arg(environment_id)::text,'')::uuid, sqlc.arg(scope)::text, t.received_at
    ) IS TRUE))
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
  AND (d.scope='default' OR route_release_environment_attribution(
    d.id, nullif(sqlc.arg(environment_id)::text,'')::uuid, sqlc.arg(scope)::text, t.received_at
  ))
GROUP BY d.id
LIMIT 2;

-- name: InsertRouteReleaseVerdictSnapshot :one
WITH eligible AS MATERIALIZED (
 SELECT a.id AS app_id,a.account_id,d.id AS candidate_id
 FROM apps a JOIN deployments d ON d.app_id=a.id
 WHERE a.id=sqlc.arg(app_id) AND a.account_id=sqlc.arg(account_id) AND a.status<>'deleted'
 AND d.id=sqlc.arg(candidate_deployment_id) AND d.deleted_at IS NULL
), coverage AS MATERIALIZED (
 SELECT CASE WHEN sqlc.arg(require_current)::boolean AND EXISTS (SELECT 1 FROM eligible) THEN
  ARRAY(SELECT g.reason FROM request_analytics_coverage_gaps(ARRAY[sqlc.arg(app_id)::uuid],
   sqlc.arg(admission_until)::timestamptz, sqlc.arg(completion_until)::timestamptz,
   sqlc.arg(window_from)::timestamptz, false) g ORDER BY g.reason)
  = coalesce(sqlc.arg(expected_gaps)::text[],'{}'::text[])
 ELSE true END AS matches
), validation AS MATERIALIZED (
 SELECT matches AS coverage_matches,
  CASE WHEN sqlc.arg(require_current)::boolean AND matches AND EXISTS (SELECT 1 FROM eligible) THEN
   route_release_measurements_match(
    sqlc.arg(account_id)::uuid, sqlc.arg(app_id)::uuid, sqlc.arg(scope)::text, sqlc.narg(environment_id)::uuid,
    sqlc.arg(baseline_deployment_id)::uuid, sqlc.arg(candidate_deployment_id)::uuid, sqlc.arg(window_from)::timestamptz,
    sqlc.arg(admission_until)::timestamptz, sqlc.arg(completion_until)::timestamptz, sqlc.arg(expected_measurements)::jsonb)
  ELSE true END AS measurements_match
 FROM coverage
), inserted AS (
 INSERT INTO route_release_verdict_snapshots(app_id,account_id,candidate_deployment_id,evidence_sha256,evidence)
 SELECT e.app_id,e.account_id,e.candidate_id,sqlc.arg(evidence_sha256),sqlc.arg(evidence)::jsonb
 FROM eligible e CROSS JOIN validation
 WHERE validation.coverage_matches AND validation.measurements_match
 ON CONFLICT(app_id,evidence_sha256) DO NOTHING
)
SELECT EXISTS (SELECT 1 FROM eligible) AS candidate_eligible,
 coverage_matches::boolean, measurements_match::boolean FROM validation;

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
WITH eligible AS MATERIALIZED (
 SELECT a.id AS app_id,a.account_id,d.id AS candidate_id
 FROM apps a JOIN deployments d ON d.app_id=a.id
 WHERE a.id=sqlc.arg(app_id) AND a.account_id=sqlc.arg(account_id) AND a.status<>'deleted'
 AND d.id=sqlc.arg(candidate_deployment_id) AND d.deleted_at IS NULL
), coverage AS MATERIALIZED (
 SELECT CASE WHEN sqlc.arg(require_current)::boolean AND EXISTS (SELECT 1 FROM eligible) THEN
  ARRAY(SELECT g.reason FROM request_analytics_coverage_gaps(ARRAY[sqlc.arg(app_id)::uuid],
   sqlc.arg(admission_until)::timestamptz, sqlc.arg(completion_until)::timestamptz,
   sqlc.arg(window_from)::timestamptz, false) g ORDER BY g.reason)
  = coalesce(sqlc.arg(expected_gaps)::text[],'{}'::text[])
 ELSE true END AS matches
), validation AS MATERIALIZED (
 SELECT matches AS coverage_matches,
  CASE WHEN sqlc.arg(require_current)::boolean AND matches AND EXISTS (SELECT 1 FROM eligible) THEN
   route_release_measurements_match(
    sqlc.arg(account_id)::uuid, sqlc.arg(app_id)::uuid, sqlc.arg(scope)::text, sqlc.narg(environment_id)::uuid,
    sqlc.arg(baseline_deployment_id)::uuid, sqlc.arg(candidate_deployment_id)::uuid, sqlc.arg(window_from)::timestamptz,
    sqlc.arg(admission_until)::timestamptz, sqlc.arg(completion_until)::timestamptz, sqlc.arg(expected_measurements)::jsonb)
  ELSE true END AS measurements_match
 FROM coverage
), inserted AS (
 INSERT INTO route_release_review_snapshots(app_id,account_id,candidate_deployment_id,scope,environment_id,evidence_sha256,evidence)
 SELECT e.app_id,e.account_id,e.candidate_id,sqlc.arg(scope),sqlc.narg(environment_id)::uuid,sqlc.arg(evidence_sha256),sqlc.arg(evidence)::jsonb
 FROM eligible e CROSS JOIN validation
 WHERE validation.coverage_matches AND validation.measurements_match
 ON CONFLICT(app_id,evidence_sha256) DO NOTHING
)
SELECT EXISTS (SELECT 1 FROM eligible) AS candidate_eligible,
 coverage_matches::boolean, measurements_match::boolean FROM validation;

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
