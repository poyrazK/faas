-- filename: 20261225092836200_analytics_anonymous_events_validate.sql
-- migration-compat: expand
-- ADR-20261220100138 §3: validates the customer CHECK added NOT VALID by
-- 20261225092836100 in its own transaction, so the scan runs under a lock
-- that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE analytics_events VALIDATE CONSTRAINT analytics_events_customer_chk;

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
-- Nothing to undo: 20261225092836100's down drops the constraint.
SELECT 1;
