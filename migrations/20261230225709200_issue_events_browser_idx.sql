-- filename: 20261230225709200_issue_events_browser_idx.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20261230093736: the rate check and the eviction of the oldest browser
-- event read only browser rows.
-- A cancelled build can leave an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS issue_events_browser_idx;
CREATE INDEX CONCURRENTLY issue_events_browser_idx ON issue_events (app_id, received_at) WHERE browser;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS issue_events_browser_idx;

RESET lock_timeout;
