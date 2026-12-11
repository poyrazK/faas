-- filename: 20261210182230200_edge_rule_events_waf_locations_validate.sql
-- migration-compat: expand

-- Validates the previous migration's match-location check.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE edge_rule_events VALIDATE CONSTRAINT edge_rule_events_waf_locations_chk;

-- +goose Down
SELECT 1;
