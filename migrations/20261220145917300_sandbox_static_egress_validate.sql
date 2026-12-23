-- filename: 20261220145917300_sandbox_static_egress_validate.sql
-- migration-compat: expand
-- ADR-20261220090000: validates the CHECKs 20261220145917100 and 150 added NOT VALID. Its own
-- transaction, so the validation scans under a lock that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE static_egress_addresses VALIDATE CONSTRAINT static_egress_addresses_kind_check;
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_static_egress_check;

-- +goose Down
-- A validated CHECK stays; 20261220145917100 and 150 drop theirs with their columns.
SELECT 1;
