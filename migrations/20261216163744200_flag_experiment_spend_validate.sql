-- filename: 20261216163744200_flag_experiment_spend_validate.sql
-- migration-compat: expand
-- ADR-20261215190241 slice 1: validates the CHECK 20261216163744100 added
-- NOT VALID, in its own transaction, so the scan holds a lock that never
-- blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE flag_experiment_units VALIDATE CONSTRAINT flag_experiment_units_spend_chk;

-- +goose Down
-- Nothing: an unvalidated CHECK still checks new rows, and
-- 20261216163744100's down drops it.
SELECT 1;
