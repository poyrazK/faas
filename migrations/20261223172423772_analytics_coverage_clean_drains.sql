-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- A release drains each node, stops its gateway after a full delivery and
-- starts a new one. Analytics answered by rollups now treats that recorded
-- clean drain as time out of service, as release cohorts already do, instead
-- of a hole that leaves every window over a release unknown (ADR-20261103113952
-- amendment 7). Raw completeness and release cohorts are unchanged.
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
 WHERE (p_rollups::boolean OR a.until<p_window_until::timestamptz)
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
 SELECT n.node_name,n.required_from,n.required_from AS covered_by,
  least(p_window_until::timestamptz,d.delivered_until) AS required_until
 FROM serving_starts n LEFT JOIN drains d ON d.node_name=n.node_name AND d.drain_order=1
 WHERE d.drained_at IS NULL OR d.drained_at>n.required_from
 UNION ALL
 -- A node resumes just before its new gateway's first heartbeat. Analytics
 -- windows allow the 30 s silence grace record_telemetry_coverage gives a
 -- clean restart; release cohorts still need proof from the resume itself.
 SELECT d.node_name,d.resumed_at,
  CASE WHEN p_rollups::boolean THEN least(d.resumed_at+interval '30 seconds',p_window_until::timestamptz) ELSE d.resumed_at END,
  least(p_window_until::timestamptz,d.next_delivery)
 FROM drains d CROSS JOIN admissions a WHERE d.resumed_at<a.until
), evidence AS (
 SELECT p.node_name, CASE WHEN p_rollups::boolean AND EXISTS(
 SELECT 1 FROM request_analytics_coverage_intervals i WHERE i.node_name=p.node_name AND i.source_kind='analytics'
 AND i.covered_since<=p.covered_by AND i.covered_until>=p.required_until
 ) THEN 'analytics' ELSE 'raw' END::text AS source_kind,
 p.required_from,p.covered_by,p.required_until FROM serving_periods p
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
 AND i.covered_since<=e.covered_by AND i.covered_until>=e.required_until))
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

-- +goose Down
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
