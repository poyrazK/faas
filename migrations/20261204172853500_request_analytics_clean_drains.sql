-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- The final heartbeat is overwritten if the node returns. Keep its
-- delivery cutoff paired with the period when the node was out of service.
CREATE TABLE IF NOT EXISTS request_analytics_clean_drains (
 node_name text NOT NULL CHECK (node_name <> ''),
 drained_at timestamptz NOT NULL,
 delivered_until timestamptz NOT NULL CHECK (delivered_until >= drained_at),
 resumed_at timestamptz CHECK (resumed_at >= drained_at),
 PRIMARY KEY (node_name, drained_at)
);
CREATE UNIQUE INDEX IF NOT EXISTS request_analytics_clean_drains_open_idx
 ON request_analytics_clean_drains(node_name) WHERE resumed_at IS NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION request_analytics_record_clean_drain() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE drained_at timestamptz;
BEGIN
 -- Serialize with a concurrent lifecycle update that could reopen admissions.
 SELECT c.drain_completed_at INTO drained_at FROM compute_nodes c
 WHERE c.name=NEW.node_name AND c.lifecycle IN ('maintenance','retired')
   AND c.drain_completed_at<=NEW.source_at
 FOR SHARE;
 IF FOUND THEN
  INSERT INTO request_analytics_clean_drains(node_name,drained_at,delivered_until)
  VALUES(NEW.node_name,drained_at,NEW.source_at) ON CONFLICT DO NOTHING;
 END IF;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION request_analytics_close_clean_drain() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE request_analytics_clean_drains SET resumed_at=greatest(drained_at,clock_timestamp())
 WHERE node_name=NEW.name AND resumed_at IS NULL;
 RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER request_analytics_record_clean_drain
 AFTER INSERT OR UPDATE OF clean_stop_at ON request_telemetry_coverage
 FOR EACH ROW WHEN (NEW.clean_stop_at IS NOT NULL AND NEW.pending_count=0 AND NEW.healthy_since IS NOT NULL)
 EXECUTE FUNCTION request_analytics_record_clean_drain();

CREATE OR REPLACE TRIGGER request_analytics_close_clean_drain
 AFTER INSERT OR UPDATE OF lifecycle ON compute_nodes
 FOR EACH ROW WHEN (NEW.active)
 EXECUTE FUNCTION request_analytics_close_clean_drain();

-- Retain clean drains that are still verifiable from the latest heartbeat.
INSERT INTO request_analytics_clean_drains(node_name,drained_at,delivered_until)
SELECT c.name,c.drain_completed_at,t.source_at
FROM compute_nodes c JOIN request_telemetry_coverage t ON t.node_name=c.name
WHERE c.lifecycle IN ('maintenance','retired') AND c.drain_completed_at<=t.source_at
 AND t.clean_stop_at IS NOT NULL AND t.pending_count=0 AND t.healthy_since IS NOT NULL
ON CONFLICT DO NOTHING;

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT FROM pg_roles WHERE rolname='faas_runtime') THEN
  GRANT SELECT,INSERT,UPDATE ON request_analytics_clean_drains TO faas_runtime;
 END IF;
END $$;
-- +goose StatementEnd

-- Reviews read and persist against the same coverage rules. The save calls
-- this stable function inside its INSERT statement's database snapshot.
-- Prefer independent gateway counting proof for rollups and raw delivery
-- proof for request cohorts.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION request_analytics_coverage_gaps(p_app_ids uuid[], p_admission_until timestamptz, p_window_until timestamptz, p_window_from timestamptz, p_rollups boolean)
RETURNS TABLE(app_id uuid, reason text) LANGUAGE sql STABLE AS $$
WITH scope AS (
 SELECT DISTINCT unnest(p_app_ids::uuid[]) AS app_id
), admissions AS (
 -- A release can admit requests before the delivery proof window ends.
 SELECT COALESCE(p_admission_until::timestamptz, p_window_until::timestamptz) AS until
), participating_nodes AS (
 -- A node that went silent may still have served the window, but one that
 -- finished draining out of the fleet before it began served none of it
 -- (prod 2026-11-24: two nodes retired days earlier left every window
 -- telemetry_coverage_unknown).
 SELECT w.node_name FROM request_analytics_coverage_watermarks w WHERE w.registered_at < (SELECT until FROM admissions)
 AND NOT EXISTS(SELECT 1 FROM compute_nodes c WHERE c.name=w.node_name AND NOT c.active
  AND c.drain_completed_at <= p_window_from::timestamptz AND w.source_at <= c.drain_completed_at)
 UNION
 SELECT name AS node_name FROM compute_nodes WHERE active AND created_at < (SELECT until FROM admissions)
 UNION
 SELECT node_name FROM request_analytics_coverage_intervals WHERE covered_since < (SELECT until FROM admissions) AND covered_until>=p_window_from::timestamptz
), drains AS (
 -- Each verified drain closes one serving period. Keep later drains too
 -- when a gateway resumed in time to admit more requests for this release.
 SELECT h.node_name,h.drained_at,h.delivered_until,h.resumed_at,
  row_number() OVER history AS drain_order,
  lead(h.delivered_until) OVER history AS next_delivery
 FROM participating_nodes n CROSS JOIN admissions a
 JOIN request_analytics_clean_drains h ON h.node_name=n.node_name
 WHERE a.until<p_window_until::timestamptz AND NOT p_rollups::boolean
  AND h.drained_at<p_window_until::timestamptz
  AND (h.resumed_at IS NULL OR h.resumed_at>p_window_from::timestamptz)
 WINDOW history AS (PARTITION BY h.node_name ORDER BY h.drained_at)
), serving_starts AS (
 -- Release cohorts need proof only from a new gateway's first possible
 -- admission. Earlier history under the same name can predate registration.
 SELECT n.node_name, CASE
  WHEN a.until<p_window_until AND NOT p_rollups AND c.created_at>p_window_from AND c.created_at<a.until
   AND NOT EXISTS(SELECT 1 FROM request_analytics_coverage_watermarks w
                  WHERE w.node_name=n.node_name AND w.registered_at<c.created_at)
   AND NOT EXISTS(SELECT 1 FROM request_analytics_coverage_intervals i
                  WHERE i.node_name=n.node_name AND i.covered_since<c.created_at)
   AND NOT EXISTS(SELECT 1 FROM request_analytics_clean_drains h
                  WHERE h.node_name=n.node_name AND h.drained_at<c.created_at)
  THEN c.created_at ELSE p_window_from END AS required_from
 FROM participating_nodes n CROSS JOIN admissions a
 LEFT JOIN compute_nodes c ON c.name=n.node_name
), serving_periods AS (
 -- Start at the first possible admission unless a verified drain was already
 -- in effect. Require delivery through the terminal heartbeat of each period.
 SELECT n.node_name,n.required_from,
  least(p_window_until::timestamptz,d.delivered_until) AS required_until
 FROM serving_starts n LEFT JOIN drains d ON d.node_name=n.node_name AND d.drain_order=1
 WHERE d.drained_at IS NULL OR d.drained_at>n.required_from
 UNION ALL
 SELECT d.node_name,d.resumed_at,least(p_window_until::timestamptz,d.next_delivery)
 FROM drains d CROSS JOIN admissions a WHERE d.resumed_at<a.until
), evidence AS (
 SELECT p.node_name, CASE WHEN p_rollups::boolean AND EXISTS(
 SELECT 1 FROM request_analytics_coverage_intervals i WHERE i.node_name=p.node_name AND i.source_kind='analytics'
 AND i.covered_since<=p.required_from AND i.covered_until>=p.required_until
 ) THEN 'analytics' ELSE 'raw' END::text AS source_kind,
 p.required_from,p.required_until FROM serving_periods p
), pending_app_gaps AS (
 SELECT node_name,'raw'::text AS source_kind,app_id,coalesce(pending_since,last_gap_at) AS pending_since FROM request_telemetry_app_gaps WHERE pending_count>0
 UNION ALL
 SELECT node_name,'analytics'::text AS source_kind,app_id,coalesce(pending_since,last_gap_at) AS pending_since FROM request_analytics_app_gaps WHERE pending_count>0
), gaps AS (
 SELECT scope.app_id, 'telemetry_coverage_unknown'::text AS reason FROM scope WHERE NOT EXISTS(SELECT 1 FROM evidence)
 OR (p_rollups::boolean AND EXISTS(SELECT 1 FROM evidence WHERE source_kind='raw') AND NOT EXISTS(
 SELECT 1 FROM request_analytics_rollup_audit WHERE app_id=scope.app_id AND audited_since<=p_window_from::timestamptz))
 OR EXISTS(SELECT 1 FROM request_analytics_coverage_gaps g JOIN evidence e USING(node_name,source_kind)
 WHERE g.app_id=scope.app_id AND g.history_incomplete AND g.gap_from>p_window_from::timestamptz)
 OR EXISTS(SELECT 1 FROM evidence e WHERE NOT EXISTS(
 SELECT 1 FROM request_analytics_coverage_intervals i WHERE i.node_name=e.node_name AND i.source_kind=e.source_kind
 AND i.covered_since<=e.required_from AND i.covered_until>=e.required_until))
 UNION
 SELECT scope.app_id, 'telemetry_window_incomplete'::text FROM scope WHERE EXISTS(
 SELECT 1 FROM request_analytics_coverage_gaps g JOIN evidence e USING(node_name,source_kind)
 WHERE g.app_id=scope.app_id AND g.gap_from<e.required_until AND g.gap_until>=e.required_from)
 UNION
 -- A live backlog holds rows recorded since it began: since the heartbeat
 -- before the one that first reported it, which had not counted them.
 -- Earlier windows keep their proof.
 -- Loss is a coverage gap, above.
 SELECT scope.app_id, 'telemetry_ingestion_pending'::text FROM scope WHERE EXISTS(
 SELECT 1 FROM pending_app_gaps p JOIN evidence e USING(node_name,source_kind)
 WHERE p.app_id=scope.app_id AND p.pending_since<e.required_until)
 UNION
 -- A pending rollup marker that outlived the rollup cadence was settled by a
 -- rollup that did not clear it if its own minute rolled up; otherwise that
 -- minute was never counted. An hour row proves nothing about one minute.
 SELECT w.app_id, CASE WHEN w.state='lost' THEN 'telemetry_window_incomplete'
 WHEN w.bucket_start>=now()-interval '15 minutes' THEN 'telemetry_ingestion_pending'
 WHEN EXISTS(SELECT 1 FROM request_analytics_minutes m WHERE m.app_id=w.app_id AND m.bucket_start=w.bucket_start) THEN NULL
 ELSE 'telemetry_window_incomplete' END
 FROM request_analytics_rollup_windows w JOIN scope USING (app_id) WHERE p_rollups::boolean
 AND w.bucket_start<p_window_until::timestamptz AND w.bucket_start+interval '1 minute'>p_window_from::timestamptz
)
SELECT DISTINCT gaps.app_id, gaps.reason FROM gaps WHERE gaps.reason IS NOT NULL
$$;
-- +goose StatementEnd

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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION route_release_overlap_measurements(p_methods text[], p_paths text[], p_scope text, p_account_id uuid, p_app_id uuid, p_baseline_id uuid, p_candidate_id uuid, p_window_from timestamptz, p_completion_until timestamptz, p_window_until timestamptz) RETURNS TABLE(route_ordinal bigint, deployment_id text, requests bigint, weighted_sample_requests bigint, server_error_rate_pct double precision, latency_requests bigint, weighted_latency_sample_requests bigint, p95_ms int, shared_minutes bigint, latency_shared_minutes bigint, shared_from timestamptz, shared_until timestamptz, unattributed boolean, admission_unknown boolean, route_unknown boolean, ambiguous_scope boolean, latency_unattributed boolean, latency_admission_unknown boolean, latency_route_unknown boolean, latency_ambiguous_scope boolean, measurement_fingerprint text)
    LANGUAGE sql STABLE
    AS $$
WITH routes AS (
  SELECT m.method, p.path, m.route_ordinal
  FROM unnest(p_methods::text[]) WITH ORDINALITY AS m(method,route_ordinal)
  JOIN unnest(p_paths::text[]) WITH ORDINALITY AS p(path,path_ordinal) ON p.path_ordinal=m.route_ordinal
), scoped_telemetry AS NOT MATERIALIZED (
  SELECT t.method, t.route, t.deployment_id, t.latency_ms, t.status, t.count, t.admitted_minute, t.received_at, t.long_lived,
         CASE WHEN p_scope::text='production' AND d.scope='default' THEN
           CASE WHEN t.received_at<date_bin('1 minute',d.created_at,'epoch'::timestamptz) THEN false
                ELSE route_legacy_production_attribution(d.route_production_serving_gaps,d.serving_ended_at,t.admitted_minute,t.received_at) END
           ELSE true END AS in_scope
  FROM request_telemetry t
  LEFT JOIN deployments d ON d.id=t.deployment_id AND d.app_id=t.app_id
  WHERE t.account_id=p_account_id::uuid AND t.app_id=p_app_id::uuid
    AND t.deployment_id IN (p_baseline_id::uuid, p_candidate_id::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
    AND t.received_at>=p_window_from::timestamptz
    AND t.received_at<p_completion_until::timestamptz AND t.count>0
    AND (t.admitted_minute IS NULL OR (t.admitted_minute>=p_window_from::timestamptz
      AND t.admitted_minute<p_window_until::timestamptz))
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
  SELECT e.* FROM exact e JOIN deployments d ON d.id=e.deployment_id AND d.app_id=p_app_id::uuid
  WHERE e.in_scope AND e.bucket>=date_bin('1 minute',d.created_at,'epoch'::timestamptz)
    AND e.bucket<p_window_until::timestamptz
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
               WHERE d.app_id=p_app_id::uuid AND d.id IN (p_baseline_id::uuid, p_candidate_id::uuid)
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
), measurements AS (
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
         latency.unattributed,latency.admission_unknown,latency.route_unknown,latency.ambiguous_scope
), fingerprint AS (
  -- Hash the ordered batch once, using epoch values to keep time zone settings out of the digest.
  SELECT encode(sha256(convert_to((jsonb_agg(to_jsonb(m) || jsonb_build_object(
    'shared_from',extract(epoch FROM m.shared_from),'shared_until',extract(epoch FROM m.shared_until))
    ORDER BY m.route_ordinal,m.deployment_id))::text,'UTF8')),'hex') AS value
  FROM measurements m
)
SELECT m.*, f.value FROM measurements m CROSS JOIN fingerprint f;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION route_release_measurements_match(p_account_id uuid, p_app_id uuid, p_scope text, p_environment_id uuid, p_baseline_id uuid, p_candidate_id uuid, p_window_from timestamptz, p_admission_until timestamptz, p_completion_until timestamptz, p_expected jsonb) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
SELECT CASE WHEN p_expected ? 'overlap' THEN
 coalesce((
  SELECT m.measurement_fingerprint
  FROM route_release_overlap_measurements(
   ARRAY(SELECT jsonb_array_elements_text(p_expected #> '{overlap,methods}')),
   ARRAY(SELECT jsonb_array_elements_text(p_expected #> '{overlap,paths}')),
   p_scope,p_account_id,p_app_id,p_baseline_id,p_candidate_id,
   p_window_from,p_completion_until,p_admission_until
  ) m LIMIT 1
 ),'') = p_expected #>> '{overlap,fingerprint}'
 ELSE true END
 AND CASE WHEN p_expected ? 'traffic' THEN
  (SELECT m.measurement_fingerprint FROM route_traffic_measurements(
   p_scope,coalesce(p_environment_id::text,''),p_account_id,p_app_id,p_baseline_id,
   p_expected #>> '{traffic,method}',p_expected #>> '{traffic,path}',
   p_window_from,p_admission_until,p_completion_until
  ) m) = p_expected #>> '{traffic,baseline}'
  AND (SELECT m.measurement_fingerprint FROM route_traffic_measurements(
   p_scope,coalesce(p_environment_id::text,''),p_account_id,p_app_id,p_candidate_id,
   p_expected #>> '{traffic,method}',p_expected #>> '{traffic,path}',
   p_window_from,p_admission_until,p_completion_until
  ) m) = p_expected #>> '{traffic,candidate}'
 ELSE true END;
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION IF EXISTS route_release_measurements_match(uuid, uuid, text, uuid, uuid, uuid, timestamptz, timestamptz, timestamptz, jsonb);
DROP FUNCTION IF EXISTS route_release_overlap_measurements(text[], text[], text, uuid, uuid, uuid, uuid, timestamptz, timestamptz, timestamptz);
DROP FUNCTION IF EXISTS route_traffic_measurements(text, text, uuid, uuid, uuid, text, text, timestamptz, timestamptz, timestamptz);
DROP FUNCTION IF EXISTS request_analytics_coverage_gaps(uuid[], timestamptz, timestamptz, timestamptz, boolean);
DROP TRIGGER IF EXISTS request_analytics_close_clean_drain ON compute_nodes;
DROP TRIGGER IF EXISTS request_analytics_record_clean_drain ON request_telemetry_coverage;
DROP FUNCTION IF EXISTS request_analytics_close_clean_drain();
DROP FUNCTION IF EXISTS request_analytics_record_clean_drain();
DROP TABLE IF EXISTS request_analytics_clean_drains;
