-- filename: 20261127131000000_request_analytics_execution_path_history.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- The wider constraints accept all existing rows. Enforce them on new
-- writes immediately without scanning historical analytics under a lock.
ALTER TABLE request_analytics_hours
    DROP CONSTRAINT request_analytics_hours_check,
    DROP CONSTRAINT request_analytics_hours_dimension_kind_check,
    ADD CONSTRAINT request_analytics_hours_check
        CHECK (octet_length(method) <= 16 AND
            (dimension_kind IN ('route', 'route_path_warm', 'route_path_snapshot_restore',
                'route_path_fresh_boot', 'route_path_unknown') OR method = '')) NOT VALID,
    ADD CONSTRAINT request_analytics_hours_dimension_kind_check
        CHECK (dimension_kind IN ('route', 'country', 'referrer_host', 'ua_family', 'consumer_id',
            'route_path_warm', 'route_path_snapshot_restore', 'route_path_fresh_boot', 'route_path_unknown')) NOT VALID;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM request_analytics_hours
WHERE dimension_kind IN ('route_path_warm', 'route_path_snapshot_restore',
    'route_path_fresh_boot', 'route_path_unknown');
ALTER TABLE request_analytics_hours
    DROP CONSTRAINT request_analytics_hours_check,
    DROP CONSTRAINT request_analytics_hours_dimension_kind_check,
    ADD CONSTRAINT request_analytics_hours_check
        CHECK (octet_length(method) <= 16 AND (dimension_kind = 'route' OR method = '')) NOT VALID,
    ADD CONSTRAINT request_analytics_hours_dimension_kind_check
        CHECK (dimension_kind IN ('route', 'country', 'referrer_host', 'ua_family', 'consumer_id')) NOT VALID;
