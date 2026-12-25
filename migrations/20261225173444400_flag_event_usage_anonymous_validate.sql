-- filename: 20261225173444400_flag_event_usage_anonymous_validate.sql
-- migration-compat: expand
-- ADR-20261220100138 §3: validates the CHECK added NOT VALID by
-- 20261225173444300 in its own transaction, so the scan runs under a lock
-- that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE flag_event_usage VALIDATE CONSTRAINT flag_event_usage_anonymous_chk;

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
-- Nothing to undo: 20261225173444300's down drops the constraint.
SELECT 1;
