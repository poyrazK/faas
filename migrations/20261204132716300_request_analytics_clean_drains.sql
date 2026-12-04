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

CREATE TRIGGER request_analytics_record_clean_drain
 AFTER INSERT OR UPDATE OF clean_stop_at ON request_telemetry_coverage
 FOR EACH ROW WHEN (NEW.clean_stop_at IS NOT NULL AND NEW.pending_count=0 AND NEW.healthy_since IS NOT NULL)
 EXECUTE FUNCTION request_analytics_record_clean_drain();

CREATE TRIGGER request_analytics_close_clean_drain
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

-- +goose Down
DROP TRIGGER IF EXISTS request_analytics_close_clean_drain ON compute_nodes;
DROP TRIGGER IF EXISTS request_analytics_record_clean_drain ON request_telemetry_coverage;
DROP FUNCTION IF EXISTS request_analytics_close_clean_drain();
DROP FUNCTION IF EXISTS request_analytics_record_clean_drain();
DROP TABLE IF EXISTS request_analytics_clean_drains;
