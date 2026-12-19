-- filename: 20261218203509260_platform_tenant_plan_ai_limits.sql
-- migration-compat: expand
-- ADR-20261218203421: a tenant plan carries per-customer AI daily limits,
-- which the AI gateway reads live for the plan's customers in every AI
-- integration, and an AI markup that assignment copies into the rate card.
-- Null leaves the term to the layers below. The CHECK is validated by the
-- next migration.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_tenant_plans ADD COLUMN IF NOT EXISTS ai_customer_daily_token_limit bigint,
    ADD COLUMN IF NOT EXISTS ai_customer_daily_cost_limit_millicents bigint,
    ADD COLUMN IF NOT EXISTS ai_markup_basis_points bigint;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='platform_tenant_plans'::regclass
        AND conname='platform_tenant_plans_ai_chk') THEN
        ALTER TABLE platform_tenant_plans ADD CONSTRAINT platform_tenant_plans_ai_chk
            CHECK ((ai_customer_daily_token_limit IS NULL OR ai_customer_daily_token_limit BETWEEN 1 AND 100000000000)
               AND (ai_customer_daily_cost_limit_millicents IS NULL OR ai_customer_daily_cost_limit_millicents BETWEEN 1 AND 1000000000000)
               AND (ai_markup_basis_points IS NULL OR ai_markup_basis_points BETWEEN 0 AND 100000)) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_tenant_plans DROP CONSTRAINT IF EXISTS platform_tenant_plans_ai_chk;
ALTER TABLE platform_tenant_plans DROP COLUMN IF EXISTS ai_markup_basis_points,
    DROP COLUMN IF EXISTS ai_customer_daily_cost_limit_millicents,
    DROP COLUMN IF EXISTS ai_customer_daily_token_limit;
