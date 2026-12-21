-- filename: 20261221220958100_platform_tenant_features.sql
-- migration-compat: expand
-- ADR-20261221215854: tenant plans include named features.
-- platform_tenant_features is the account's catalog. A plan's features list
-- (null: the plan does not restrict features) names catalog keys; the store
-- checks them, because an array cannot carry a foreign key.
-- platform_tenant_feature_routes says which of an app's requests need a
-- feature, and platform_tenant_feature_grants gives one customer a feature
-- its plan does not include. The plan CHECK is validated by 20261221220958200.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS platform_tenant_features (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    key text NOT NULL CONSTRAINT platform_tenant_features_key_chk CHECK (key ~ '^[a-z0-9][a-z0-9_-]{0,39}$'),
    name text NOT NULL CONSTRAINT platform_tenant_features_name_chk CHECK (char_length(name) BETWEEN 1 AND 80),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, key)
);

CREATE TABLE IF NOT EXISTS platform_tenant_feature_routes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    method text NOT NULL DEFAULT '' CONSTRAINT platform_tenant_feature_routes_method_chk
        CHECK (method IN ('', 'GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE', 'OPTIONS')),
    path text NOT NULL CONSTRAINT platform_tenant_feature_routes_path_chk
        CHECK (path LIKE '/%' AND char_length(path) <= 1024),
    feature_key text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT platform_tenant_feature_routes_uniq UNIQUE (app_id, method, path, feature_key),
    CONSTRAINT platform_tenant_feature_routes_feature_fkey FOREIGN KEY (account_id, feature_key)
        REFERENCES platform_tenant_features(account_id, key)
);
CREATE INDEX IF NOT EXISTS platform_tenant_feature_routes_feature_idx
    ON platform_tenant_feature_routes (account_id, feature_key);

CREATE TABLE IF NOT EXISTS platform_tenant_feature_grants (
    tenant_id uuid NOT NULL,
    feature_key text NOT NULL,
    account_id uuid NOT NULL,
    granted_by text NOT NULL CONSTRAINT platform_tenant_feature_grants_by_chk CHECK (char_length(granted_by) <= 200),
    expires_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, feature_key),
    CONSTRAINT platform_tenant_feature_grants_tenant_fkey FOREIGN KEY (account_id, tenant_id)
        REFERENCES platform_tenants(account_id, id) ON DELETE CASCADE,
    CONSTRAINT platform_tenant_feature_grants_feature_fkey FOREIGN KEY (account_id, feature_key)
        REFERENCES platform_tenant_features(account_id, key) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS platform_tenant_feature_grants_feature_idx
    ON platform_tenant_feature_grants (account_id, feature_key);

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
DROP TABLE IF EXISTS platform_tenant_feature_grants;
DROP TABLE IF EXISTS platform_tenant_feature_routes;
DROP TABLE IF EXISTS platform_tenant_features;
