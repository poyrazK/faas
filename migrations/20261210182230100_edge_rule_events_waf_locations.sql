-- filename: 20261210182230100_edge_rule_events_waf_locations.sql
-- migration-compat: expand

-- ADR-831 amendment 27: a kind=waf detection or WAF emergency rule event
-- names where in the request it matched, as VARIABLE or VARIABLE:key
-- (ARGS:q, REQUEST_HEADERS:x-api-version). Never the matched value. The
-- check is added NOT VALID; the next migration validates it.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE edge_rule_events
    ADD COLUMN IF NOT EXISTS waf_match_locations text[] NOT NULL DEFAULT '{}';

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'edge_rule_events'::regclass
            AND conname = 'edge_rule_events_waf_locations_chk'
    ) THEN
        ALTER TABLE edge_rule_events ADD CONSTRAINT edge_rule_events_waf_locations_chk CHECK (
                cardinality(waf_match_locations) <= 8
                AND octet_length(array_to_string(waf_match_locations, '')) <= 1024
            ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE edge_rule_events
    DROP CONSTRAINT IF EXISTS edge_rule_events_waf_locations_chk,
    DROP COLUMN IF EXISTS waf_match_locations;
