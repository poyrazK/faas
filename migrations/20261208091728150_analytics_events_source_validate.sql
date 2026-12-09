-- filename: 20261208091728150_analytics_events_source_validate.sql
-- migration-compat: expand
-- ADR 20261205221000: validates the source CHECK added NOT VALID by
-- 20261208091728100 in its own transaction, so the scan runs under a lock
-- that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE analytics_events VALIDATE CONSTRAINT analytics_events_source_chk;

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
-- Nothing to undo: 20261208091728100's down drops the constraint.
SELECT 1;
