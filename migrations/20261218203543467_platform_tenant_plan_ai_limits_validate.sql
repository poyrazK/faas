-- filename: 20261218203543467_platform_tenant_plan_ai_limits_validate.sql
-- migration-compat: expand
-- ADR-20261218203421: validate the AI CHECK added NOT VALID by
-- 20261218203509260, in its own transaction.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_tenant_plans VALIDATE CONSTRAINT platform_tenant_plans_ai_chk;

-- +goose Down
SELECT 1;
