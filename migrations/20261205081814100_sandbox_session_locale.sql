-- filename: 20261205081814100_sandbox_session_locale.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- ADR-20261204171327 §1: a browser or desktop session's locale, timezone and
-- location. NULL is unset (en-US, UTC, no location), as on rows older
-- binaries wrote. apid checks the zone against its zone database; the CHECKs
-- bound what reaches the guest's start command.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS locale text;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS timezone text;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS geo_latitude double precision;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS geo_longitude double precision;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS geo_accuracy_m integer;
-- +goose StatementBegin
DO $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='sandbox_sessions'::regclass AND conname='sandbox_sessions_locale_check') THEN
  ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_locale_check
   CHECK (locale IS NULL OR locale ~ '^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$') NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='sandbox_sessions'::regclass AND conname='sandbox_sessions_timezone_check') THEN
  ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_timezone_check
   CHECK (timezone IS NULL OR (char_length(timezone) <= 64 AND timezone ~ '^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+){0,2}$')) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='sandbox_sessions'::regclass AND conname='sandbox_sessions_geolocation_check') THEN
  ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_geolocation_check
   CHECK ((geo_latitude IS NULL AND geo_longitude IS NULL AND geo_accuracy_m IS NULL)
     OR (geo_latitude IS NOT NULL AND geo_longitude IS NOT NULL AND geo_accuracy_m IS NOT NULL
       AND geo_latitude BETWEEN -90 AND 90 AND geo_longitude BETWEEN -180 AND 180 AND geo_accuracy_m BETWEEN 1 AND 100000)) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_locale_check;
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_timezone_check;
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_geolocation_check;

-- ADR-20261204171327 §2: the country a customer's egress proxy exits in,
-- whose locale and timezone are a session's defaults.
ALTER TABLE sandbox_egress_proxies ADD COLUMN IF NOT EXISTS country text;
-- +goose StatementBegin
DO $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='sandbox_egress_proxies'::regclass AND conname='sandbox_egress_proxies_country_check') THEN
  ALTER TABLE sandbox_egress_proxies ADD CONSTRAINT sandbox_egress_proxies_country_check
   CHECK (country IS NULL OR country ~ '^[A-Z]{2}$') NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_egress_proxies VALIDATE CONSTRAINT sandbox_egress_proxies_country_check;

-- +goose Down
SET lock_timeout = '5s';
ALTER TABLE sandbox_egress_proxies DROP CONSTRAINT IF EXISTS sandbox_egress_proxies_country_check;
ALTER TABLE sandbox_egress_proxies DROP COLUMN IF EXISTS country;
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_geolocation_check;
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_timezone_check;
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_locale_check;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS geo_accuracy_m;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS geo_longitude;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS geo_latitude;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS timezone;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS locale;
