-- filename: 20261222214653300_platform_tenant_features_validate.sql
-- migration-compat: expand
-- ADR-20261221215854: validates the plan features CHECK 20261222214653200 added NOT
-- VALID, in its own transaction so writes are not blocked for the scan.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_tenant_plans VALIDATE CONSTRAINT platform_tenant_plans_features_chk;

-- +goose Down
SELECT 1;
