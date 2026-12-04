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
), serving_periods AS (
 -- Start at the requested bound unless a verified drain was already in
 -- effect. Require delivery through the terminal heartbeat of each period.
 SELECT n.node_name,p_window_from::timestamptz AS required_from,
  least(p_window_until::timestamptz,d.delivered_until) AS required_until
 FROM participating_nodes n LEFT JOIN drains d ON d.node_name=n.node_name AND d.drain_order=1
 WHERE d.drained_at IS NULL OR d.drained_at>p_window_from::timestamptz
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

-- +goose Down
DROP FUNCTION IF EXISTS request_analytics_coverage_gaps(uuid[], timestamptz, timestamptz, timestamptz, boolean);
DROP TRIGGER IF EXISTS request_analytics_close_clean_drain ON compute_nodes;
DROP TRIGGER IF EXISTS request_analytics_record_clean_drain ON request_telemetry_coverage;
DROP FUNCTION IF EXISTS request_analytics_close_clean_drain();
DROP FUNCTION IF EXISTS request_analytics_record_clean_drain();
DROP TABLE IF EXISTS request_analytics_clean_drains;
