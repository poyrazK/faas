-- filename: 20261127153000000_route_monitor_regression_shadow.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE route_monitors ADD COLUMN regression_shadow jsonb NOT NULL DEFAULT '{}'::jsonb
    CHECK (jsonb_typeof(regression_shadow) = 'object' AND octet_length(regression_shadow::text) <= 32768);

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE route_monitors DROP COLUMN regression_shadow;
