-- name: LockAccountPlatformTenantFeatures :one
-- Locks the account row, so concurrent creates cannot both pass the catalog
-- limit, and counts the catalog (ADR-20261221215854 §1).
SELECT (SELECT count(*) FROM platform_tenant_features f WHERE f.account_id = a.id)::bigint AS features
FROM accounts a WHERE a.id = sqlc.arg(account_id) FOR UPDATE OF a;

-- name: InsertPlatformTenantFeature :one
INSERT INTO platform_tenant_features (account_id, key, name)
VALUES (sqlc.arg(account_id), sqlc.arg(key), sqlc.arg(name))
RETURNING *;

-- name: ListPlatformTenantFeatures :many
SELECT * FROM platform_tenant_features WHERE account_id = sqlc.arg(account_id) ORDER BY key;

-- name: RenamePlatformTenantFeature :one
UPDATE platform_tenant_features SET name = sqlc.arg(name), updated_at = now()
WHERE account_id = sqlc.arg(account_id) AND key = sqlc.arg(key)
RETURNING *;

-- name: LockPlatformTenantFeature :one
-- Conflicts with SharePlatformTenantFeatures, so a delete and a plan that
-- names the feature serialize.
SELECT key FROM platform_tenant_features
WHERE account_id = sqlc.arg(account_id) AND key = sqlc.arg(key) FOR UPDATE;

-- name: SharePlatformTenantFeatures :many
-- The catalog keys among the given ones, held until commit.
SELECT key FROM platform_tenant_features
WHERE account_id = sqlc.arg(account_id) AND key = ANY(sqlc.arg(keys)::text[])
ORDER BY key FOR SHARE;

-- name: PlatformTenantFeatureInUse :one
SELECT (EXISTS (SELECT 1 FROM platform_tenant_plans p
                WHERE p.account_id = sqlc.arg(account_id) AND sqlc.arg(key)::text = ANY(p.features))
     OR EXISTS (SELECT 1 FROM platform_tenant_feature_routes r
                WHERE r.account_id = sqlc.arg(account_id) AND r.feature_key = sqlc.arg(key)::text))::boolean AS in_use;

-- name: DeletePlatformTenantFeature :exec
DELETE FROM platform_tenant_features WHERE account_id = sqlc.arg(account_id) AND key = sqlc.arg(key);

-- name: LockAppPlatformTenantFeatureRoutes :one
-- Locks the account's app and counts its feature routes (§2). No row: not
-- the account's app.
SELECT (SELECT count(*) FROM platform_tenant_feature_routes r WHERE r.app_id = a.id)::bigint AS routes
FROM apps a WHERE a.id = sqlc.arg(app_id) AND a.account_id = sqlc.arg(account_id) FOR UPDATE OF a;

-- name: InsertPlatformTenantFeatureRoute :one
INSERT INTO platform_tenant_feature_routes (account_id, app_id, method, path, feature_key)
VALUES (sqlc.arg(account_id), sqlc.arg(app_id), sqlc.arg(method), sqlc.arg(path), sqlc.arg(feature_key))
RETURNING *;

-- name: ListPlatformTenantFeatureRoutes :many
-- An app's feature routes. The join drops routes left by an app that moved
-- to another account: their features belong to the old one.
SELECT r.* FROM platform_tenant_feature_routes r
JOIN apps a ON a.id = r.app_id AND a.account_id = r.account_id
WHERE r.app_id = sqlc.arg(app_id)
ORDER BY r.path, r.method, r.feature_key;

-- name: DeletePlatformTenantFeatureRoute :execrows
DELETE FROM platform_tenant_feature_routes
WHERE account_id = sqlc.arg(account_id) AND app_id = sqlc.arg(app_id) AND id = sqlc.arg(id);

-- name: UpsertPlatformTenantFeatureGrant :one
-- Granting again replaces the end date and who granted it (§4).
INSERT INTO platform_tenant_feature_grants (tenant_id, feature_key, account_id, granted_by, expires_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(feature_key), sqlc.arg(account_id), sqlc.arg(granted_by), sqlc.narg(expires_at))
ON CONFLICT (tenant_id, feature_key) DO UPDATE SET
    granted_by = EXCLUDED.granted_by, expires_at = EXCLUDED.expires_at, created_at = now()
WHERE platform_tenant_feature_grants.account_id = EXCLUDED.account_id
RETURNING *;

-- name: ListPlatformTenantFeatureGrants :many
SELECT * FROM platform_tenant_feature_grants
WHERE account_id = sqlc.arg(account_id) AND tenant_id = sqlc.arg(tenant_id)
ORDER BY feature_key;

-- name: DeletePlatformTenantFeatureGrant :execrows
DELETE FROM platform_tenant_feature_grants
WHERE account_id = sqlc.arg(account_id) AND tenant_id = sqlc.arg(tenant_id) AND feature_key = sqlc.arg(feature_key);

-- name: PlatformTenantEffectiveFeatures :one
-- What a customer has at the given time (§3): the features of its plan in
-- effect (restricted is false without a plan, or with one whose features are
-- null), its live grants, and when either next changes by itself. No row: no
-- such customer.
SELECT t.account_id,
       COALESCE(p.features IS NOT NULL, false)::boolean AS restricted,
       COALESCE(p.features, '{}')::text[] AS plan_features,
       ARRAY(SELECT g.feature_key FROM platform_tenant_feature_grants g
             WHERE g.tenant_id = t.id AND g.account_id = t.account_id
               AND (g.expires_at IS NULL OR g.expires_at > sqlc.arg(at)::timestamptz)
             ORDER BY g.feature_key)::text[] AS granted,
       LEAST((SELECT min(a.effective_from) FROM platform_tenant_plan_assignments a
              WHERE a.tenant_id = t.id AND a.effective_from > sqlc.arg(at)::timestamptz),
             (SELECT min(g.expires_at) FROM platform_tenant_feature_grants g
              WHERE g.tenant_id = t.id AND g.expires_at > sqlc.arg(at)::timestamptz))::timestamptz AS next_change
FROM platform_tenants t
LEFT JOIN LATERAL (
    SELECT pl.features FROM platform_tenant_plan_assignments a
    JOIN platform_tenant_plans pl ON pl.id = a.plan_id AND pl.account_id = a.account_id
    WHERE a.tenant_id = t.id AND a.effective_from <= sqlc.arg(at)::timestamptz
    ORDER BY a.effective_from DESC, a.created_at DESC
    LIMIT 1
) p ON true
WHERE t.id = sqlc.arg(tenant_id);
