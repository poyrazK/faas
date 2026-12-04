-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE deployments ADD COLUMN IF NOT EXISTS route_production_serving_gaps tstzmultirange NOT NULL DEFAULT '{}';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stamp_deployment_serving_ended_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.status = 'live' AND NEW.traffic_percent > 0 THEN
  -- Keep the previous cutover when a legacy deployment resumes serving.
  IF OLD.scope = 'default' AND NEW.scope = 'default' AND OLD.serving_ended_at IS NOT NULL THEN
   NEW.route_production_serving_gaps := OLD.route_production_serving_gaps
    + tstzmultirange(tstzrange(OLD.serving_ended_at, greatest(OLD.serving_ended_at, clock_timestamp()), '[)'));
  END IF;
  NEW.serving_ended_at := NULL;
 ELSIF OLD.status = 'live' AND OLD.traffic_percent > 0 AND NEW.status <> 'snapshotting' THEN
  -- Requests can still complete between transaction start and this update.
  NEW.serving_ended_at := clock_timestamp();
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION route_legacy_production_attribution(
 serving_gaps tstzmultirange, serving_ended_at timestamptz, admitted_minute timestamptz, received_at timestamptz
) RETURNS boolean LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
 WITH bounds AS (
  -- A completion on a minute boundary can be the floor of a whole bucket.
  -- Other timestamps have millisecond precision on the telemetry wire.
  SELECT least(admitted_minute + interval '1 minute',
    received_at + CASE WHEN received_at = date_bin('1 minute', received_at, 'epoch'::timestamptz)
                       THEN interval '1 minute' ELSE interval '1 millisecond' END) AS admission_end,
   serving_gaps + CASE WHEN serving_ended_at IS NULL THEN '{}'::tstzmultirange
                       ELSE tstzmultirange(tstzrange(serving_ended_at, NULL, '[)')) END AS gaps
 ), admission AS (
  SELECT CASE WHEN admitted_minute >= admission_end THEN NULL
              ELSE tstzrange(admitted_minute, admission_end, '[)') END AS possible_admission, gaps
  FROM bounds
 )
 SELECT CASE WHEN gaps @> possible_admission THEN false
             WHEN NOT (gaps && possible_admission) THEN true END
 FROM admission
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION IF EXISTS route_legacy_production_attribution(tstzmultirange, timestamptz, timestamptz, timestamptz);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stamp_deployment_serving_ended_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.status = 'live' AND NEW.traffic_percent > 0 THEN
  NEW.serving_ended_at := NULL;
 ELSIF OLD.status = 'live' AND OLD.traffic_percent > 0 AND NEW.status <> 'snapshotting' THEN
  NEW.serving_ended_at := now();
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd

ALTER TABLE deployments DROP COLUMN IF EXISTS route_production_serving_gaps;
