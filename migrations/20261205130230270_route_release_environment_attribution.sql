-- migration-compat: expand
-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION route_release_environment_attribution(
  p_deployment_id uuid, p_environment_id uuid, p_scope text, p_observed_at timestamptz
) RETURNS boolean
LANGUAGE sql STABLE AS $$
SELECT CASE
  WHEN e.id IS NULL THEN NULL
  WHEN p_observed_at < e.created_at THEN false
  WHEN owner.environment_id <> e.id THEN false
  WHEN spec.environment_id IS NOT NULL THEN spec.environment_id = e.id
  WHEN EXISTS (
    SELECT 1 FROM project_release_activation_receipts r
    WHERE r.deployment_id = d.id AND r.project_id = e.project_id
      AND r.environment = e.slug AND r.recorded_at >= e.created_at
  ) THEN true
  WHEN EXISTS (
    SELECT 1 FROM project_release_sets rs JOIN project_release_members member ON member.release_id = rs.id
    WHERE rs.project_id = e.project_id AND rs.account_id = e.account_id
      AND rs.environment_slug = e.slug AND rs.active
      AND member.app_id = a.id AND member.deployment_id = d.id
  ) THEN true
  WHEN d.created_at < e.created_at THEN false
  -- Legacy named environments could serve a deployment before workload
  -- pins and runtime owners were recorded. Production requires a receipt.
  WHEN e.slug <> 'production' AND owner.deployment_id IS NULL AND ds.deployment_id IS NULL THEN true
  ELSE NULL
END
FROM deployments d JOIN apps a ON a.id = d.app_id
LEFT JOIN project_environments e ON e.id = p_environment_id AND e.slug = p_scope
  AND e.project_id = a.project_id AND e.account_id = a.account_id
LEFT JOIN deployment_runtime_environment_owners owner ON owner.deployment_id = d.id
LEFT JOIN project_environment_workload_deployment_specs ds ON ds.deployment_id = d.id
LEFT JOIN project_environment_workload_specs spec ON spec.id = ds.spec_id AND spec.app_id = d.app_id
WHERE d.id = p_deployment_id;
$$;
-- +goose StatementEnd

-- Keep admission-window and saved-review evidence on the same measurements
-- while resolving graph and legacy environment ownership.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION route_traffic_measurements(p_scope text, p_environment_id text, p_account_id uuid, p_app_id uuid, p_deployment_id uuid, p_method text, p_path text, p_window_from timestamptz, p_window_until timestamptz, p_cohort_completed_until timestamptz) RETURNS TABLE(requests bigint, error_requests bigint, latency_requests bigint, p95_ms int, last_observed_at timestamptz, ambiguous_scope boolean, route_unknown boolean, admission_unknown boolean, measurement_fingerprint text)
    LANGUAGE sql STABLE
    AS $$
WITH route_rows AS (
  SELECT t.latency_ms, t.count, t.status, t.received_at, t.long_lived,
         t.route IN ('__route_other__', t.method || ' __route_other__') AS fallback_route,
         (p_cohort_completed_until::timestamptz IS NOT NULL AND t.admitted_minute IS NULL) AS missing_admission,
         CASE WHEN p_scope::text='' THEN true
              WHEN d.id IS NULL THEN NULL
              -- Production used the legacy default scope before named cutover.
              -- Use deployment creation as the lower bound. Promotion to
              -- 100% can happen after a release has already served traffic.
              WHEN p_scope::text='production' AND d.scope='default' THEN
                CASE WHEN t.received_at<date_bin('1 minute',d.created_at,'epoch'::timestamptz) THEN false
                     ELSE route_legacy_production_attribution(d.route_production_serving_gaps,d.serving_ended_at,t.admitted_minute,t.received_at) END
              WHEN d.scope<>p_scope::text THEN false
              WHEN d.scope='default' THEN true
              ELSE route_release_environment_attribution(
                d.id, nullif(p_environment_id, '')::uuid, p_scope, t.received_at
              ) END AS in_scope
  FROM request_telemetry t
  LEFT JOIN deployments d ON p_scope::text<>'' AND d.id=t.deployment_id AND d.app_id=t.app_id
  WHERE t.account_id=p_account_id AND t.app_id=p_app_id
  AND (p_deployment_id::uuid IS NULL OR t.deployment_id IN (
    p_deployment_id::uuid, '00000000-0000-0000-0000-000000000000'::uuid
  ))
  AND t.method=p_method::text
  AND t.route IN (p_path::text, t.method || ' ' || p_path::text, '__route_other__', t.method || ' __route_other__')
  AND t.received_at>=p_window_from
  AND t.received_at<coalesce(p_cohort_completed_until::timestamptz,p_window_until::timestamptz)
  AND (p_cohort_completed_until::timestamptz IS NULL OR t.admitted_minute IS NULL
       OR (t.admitted_minute>=p_window_from AND t.admitted_minute<p_window_until))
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
), measurements AS (
SELECT coalesce(sum(requests),0)::bigint AS requests,
       coalesce(sum(errors),0)::bigint AS error_requests,
       coalesce(sum(latency_requests),0)::bigint AS latency_requests,
       coalesce(min(latency_ms) FILTER (WHERE latency_requests > 0 AND cumulative >= total * 0.95),0)::int AS p95_ms,
       max(last_received)::timestamptz AS last_observed_at,
       coalesce(bool_or(ambiguous_scope),false)::boolean AS ambiguous_scope,
       coalesce(bool_or(route_unknown),false)::boolean AS route_unknown,
       coalesce(bool_or(admission_unknown),false)::boolean AS admission_unknown
FROM ranked
)
SELECT m.*, encode(sha256(convert_to((to_jsonb(m) || jsonb_build_object(
 'last_observed_at',extract(epoch FROM m.last_observed_at)))::text,'UTF8')),'hex')
FROM measurements m;
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION route_traffic_measurements(p_scope text, p_environment_id text, p_account_id uuid, p_app_id uuid, p_deployment_id uuid, p_method text, p_path text, p_window_from timestamptz, p_window_until timestamptz, p_cohort_completed_until timestamptz) RETURNS TABLE(requests bigint, error_requests bigint, latency_requests bigint, p95_ms int, last_observed_at timestamptz, ambiguous_scope boolean, route_unknown boolean, admission_unknown boolean, measurement_fingerprint text)
    LANGUAGE sql STABLE
    AS $$
WITH route_rows AS (
  SELECT t.latency_ms, t.count, t.status, t.received_at, t.long_lived,
         t.route IN ('__route_other__', t.method || ' __route_other__') AS fallback_route,
         (p_cohort_completed_until::timestamptz IS NOT NULL AND t.admitted_minute IS NULL) AS missing_admission,
         CASE WHEN p_scope::text='' THEN true
              WHEN d.id IS NULL THEN NULL
              -- Production used the legacy default scope before named cutover.
              -- Use deployment creation as the lower bound. Promotion to
              -- 100% can happen after a release has already served traffic.
              WHEN p_scope::text='production' AND d.scope='default' THEN
                CASE WHEN t.received_at<date_bin('1 minute',d.created_at,'epoch'::timestamptz) THEN false
                     ELSE route_legacy_production_attribution(d.route_production_serving_gaps,d.serving_ended_at,t.admitted_minute,t.received_at) END
              WHEN d.scope<>p_scope::text THEN false
              WHEN d.scope='default' THEN true
              WHEN EXISTS (
                SELECT 1 FROM project_environment_workload_deployment_specs ds
                JOIN project_environment_workload_specs spec ON spec.id=ds.spec_id
                WHERE ds.deployment_id=d.id AND spec.app_id=d.app_id
                AND spec.environment_id=nullif(p_environment_id::text,'')::uuid
              ) THEN true
              -- Deletion removes the spec binding but retains the deployment.
              -- A deployment predating this environment cannot belong to it.
              WHEN d.created_at < (
                SELECT e.created_at FROM project_environments e
                WHERE e.id=nullif(p_environment_id::text,'')::uuid
                AND e.account_id=p_account_id AND e.slug=p_scope::text
              ) THEN false
              ELSE NULL END AS in_scope
  FROM request_telemetry t
  LEFT JOIN deployments d ON p_scope::text<>'' AND d.id=t.deployment_id AND d.app_id=t.app_id
  WHERE t.account_id=p_account_id AND t.app_id=p_app_id
  AND (p_deployment_id::uuid IS NULL OR t.deployment_id IN (
    p_deployment_id::uuid, '00000000-0000-0000-0000-000000000000'::uuid
  ))
  AND t.method=p_method::text
  AND t.route IN (p_path::text, t.method || ' ' || p_path::text, '__route_other__', t.method || ' __route_other__')
  AND t.received_at>=p_window_from
  AND t.received_at<coalesce(p_cohort_completed_until::timestamptz,p_window_until::timestamptz)
  AND (p_cohort_completed_until::timestamptz IS NULL OR t.admitted_minute IS NULL
       OR (t.admitted_minute>=p_window_from AND t.admitted_minute<p_window_until))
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
), measurements AS (
SELECT coalesce(sum(requests),0)::bigint AS requests,
       coalesce(sum(errors),0)::bigint AS error_requests,
       coalesce(sum(latency_requests),0)::bigint AS latency_requests,
       coalesce(min(latency_ms) FILTER (WHERE latency_requests > 0 AND cumulative >= total * 0.95),0)::int AS p95_ms,
       max(last_received)::timestamptz AS last_observed_at,
       coalesce(bool_or(ambiguous_scope),false)::boolean AS ambiguous_scope,
       coalesce(bool_or(route_unknown),false)::boolean AS route_unknown,
       coalesce(bool_or(admission_unknown),false)::boolean AS admission_unknown
FROM ranked
)
SELECT m.*, encode(sha256(convert_to((to_jsonb(m) || jsonb_build_object(
 'last_observed_at',extract(epoch FROM m.last_observed_at)))::text,'UTF8')),'hex')
FROM measurements m;
$$;
-- +goose StatementEnd
DROP FUNCTION route_release_environment_attribution(uuid, uuid, text, timestamptz);
