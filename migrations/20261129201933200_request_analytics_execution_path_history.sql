-- filename: 20261129201933200_request_analytics_execution_path_history.sql
-- migration-compat: expand
-- Execution-path history rows (route_path_*) in request_analytics_hours.
-- The wider checks accept all existing rows. Each is added NOT VALID under a
-- new name, validated, then the narrower check it replaces is dropped, each
-- step in its own transaction.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'request_analytics_hours'::regclass AND conname = 'request_analytics_hours_method_kind_chk') THEN
  ALTER TABLE request_analytics_hours ADD CONSTRAINT request_analytics_hours_method_kind_chk
    CHECK (octet_length(method) <= 16 AND
      (dimension_kind IN ('route', 'route_path_warm', 'route_path_snapshot_restore',
        'route_path_fresh_boot', 'route_path_unknown') OR method = '')) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'request_analytics_hours'::regclass AND conname = 'request_analytics_hours_dimension_kind_chk') THEN
  ALTER TABLE request_analytics_hours ADD CONSTRAINT request_analytics_hours_dimension_kind_chk
    CHECK (dimension_kind IN ('route', 'country', 'referrer_host', 'ua_family', 'consumer_id',
      'route_path_warm', 'route_path_snapshot_restore', 'route_path_fresh_boot', 'route_path_unknown')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE request_analytics_hours VALIDATE CONSTRAINT request_analytics_hours_method_kind_chk;
ALTER TABLE request_analytics_hours VALIDATE CONSTRAINT request_analytics_hours_dimension_kind_chk;
ALTER TABLE request_analytics_hours DROP CONSTRAINT IF EXISTS request_analytics_hours_check;
ALTER TABLE request_analytics_hours DROP CONSTRAINT IF EXISTS request_analytics_hours_dimension_kind_check;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DELETE FROM request_analytics_hours
WHERE dimension_kind IN ('route_path_warm', 'route_path_snapshot_restore',
    'route_path_fresh_boot', 'route_path_unknown');
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'request_analytics_hours'::regclass AND conname = 'request_analytics_hours_check') THEN
  ALTER TABLE request_analytics_hours ADD CONSTRAINT request_analytics_hours_check
    CHECK (octet_length(method) <= 16 AND (dimension_kind = 'route' OR method = '')) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'request_analytics_hours'::regclass AND conname = 'request_analytics_hours_dimension_kind_check') THEN
  ALTER TABLE request_analytics_hours ADD CONSTRAINT request_analytics_hours_dimension_kind_check
    CHECK (dimension_kind IN ('route', 'country', 'referrer_host', 'ua_family', 'consumer_id')) NOT VALID;
 END IF;
 ALTER TABLE request_analytics_hours DROP CONSTRAINT IF EXISTS request_analytics_hours_method_kind_chk;
 ALTER TABLE request_analytics_hours DROP CONSTRAINT IF EXISTS request_analytics_hours_dimension_kind_chk;
END $$;
-- +goose StatementEnd
RESET lock_timeout;
