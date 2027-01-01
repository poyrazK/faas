-- filename: 20261230225709300_issue_events_browser_event_idx.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20261230093736: a page's retry is found by its event ID alone, because a
-- release may have gone live since the first try.
-- A cancelled build can leave an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS issue_events_browser_event_idx;
CREATE INDEX CONCURRENTLY issue_events_browser_event_idx ON issue_events (app_id, event_id) WHERE browser;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS issue_events_browser_event_idx;

RESET lock_timeout;
