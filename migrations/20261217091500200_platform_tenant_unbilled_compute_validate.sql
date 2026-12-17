-- filename: 20261217091500200_platform_tenant_unbilled_compute_validate.sql
-- migration-compat: expand
-- ADR-20261209093623 amendment 1: validates the CHECK 20261217091500100 added
-- NOT VALID, in its own transaction, so the scan holds a lock that never
-- blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE platform_tenant_usage_minutes VALIDATE CONSTRAINT platform_tenant_usage_minutes_unbilled_compute_chk;

-- +goose Down
-- Nothing: an unvalidated CHECK still checks new rows, and 20261217091500100's
-- down drops it.
SELECT 1;
