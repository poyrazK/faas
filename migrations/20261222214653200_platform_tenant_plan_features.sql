-- filename: 20261222214653200_platform_tenant_plan_features.sql
-- migration-compat: expand
-- ADR-20261221215854: the features a tenant plan includes. Null: the plan
-- does not restrict features. The list names platform_tenant_features keys;
-- the store checks them, because an array cannot carry a foreign key. The
-- CHECK is validated by 20261222214653300.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_tenant_plans ADD COLUMN IF NOT EXISTS features text[];
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='platform_tenant_plans'::regclass
        AND conname='platform_tenant_plans_features_chk') THEN
        ALTER TABLE platform_tenant_plans ADD CONSTRAINT platform_tenant_plans_features_chk
            CHECK (features IS NULL OR cardinality(features) <= 50) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_tenant_plans DROP CONSTRAINT IF EXISTS platform_tenant_plans_features_chk;
ALTER TABLE platform_tenant_plans DROP COLUMN IF EXISTS features;
