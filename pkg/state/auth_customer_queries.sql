-- Auth organizations as platform tenants (ADR-20261209093623 slice 2).
-- apid is the only writer of both tables.

-- name: AuthCustomerLinkInsert :execrows
-- Links an app the account owns; linking again changes nothing.
INSERT INTO auth_customer_links (app_id, account_id)
SELECT a.id, a.account_id FROM apps a
WHERE a.id = sqlc.arg(app_id) AND a.account_id = sqlc.arg(account_id)
ON CONFLICT (app_id) DO NOTHING;

-- name: AuthCustomerLinkGet :one
SELECT app_id, account_id, created_at FROM auth_customer_links
WHERE app_id = sqlc.arg(app_id) AND account_id = sqlc.arg(account_id);

-- name: AuthCustomerLinkLock :one
-- Taken inside the transaction that applies an organization change, so an
-- unlink waits for it and the change never lands on a removed link.
SELECT app_id FROM auth_customer_links
WHERE app_id = sqlc.arg(app_id) AND account_id = sqlc.arg(account_id)
FOR UPDATE;

-- name: AuthCustomerLinkDelete :execrows
DELETE FROM auth_customer_links
WHERE app_id = sqlc.arg(app_id) AND account_id = sqlc.arg(account_id);

-- name: AuthCustomerOrgGet :one
SELECT app_id, org_id, account_id, platform_tenant_id, slug, status, updated_at
FROM auth_customer_orgs
WHERE app_id = sqlc.arg(app_id) AND org_id = sqlc.arg(org_id);

-- name: AuthCustomerOrgUpsert :one
INSERT INTO auth_customer_orgs (app_id, org_id, account_id, platform_tenant_id, slug, status)
VALUES (sqlc.arg(app_id), sqlc.arg(org_id), sqlc.arg(account_id), sqlc.narg(platform_tenant_id), sqlc.arg(slug), sqlc.arg(status))
ON CONFLICT (app_id, org_id) DO UPDATE
SET platform_tenant_id = EXCLUDED.platform_tenant_id, slug = EXCLUDED.slug,
    status = EXCLUDED.status, updated_at = now()
RETURNING app_id, org_id, account_id, platform_tenant_id, slug, status, updated_at;

-- name: AuthCustomerOrgDelete :exec
DELETE FROM auth_customer_orgs WHERE app_id = sqlc.arg(app_id) AND org_id = sqlc.arg(org_id);

-- name: AuthCustomerOrgList :many
-- The organizations that could not link come first: they need the owner.
SELECT app_id, org_id, account_id, platform_tenant_id, slug, status, updated_at
FROM auth_customer_orgs
WHERE app_id = sqlc.arg(app_id) AND account_id = sqlc.arg(account_id)
ORDER BY (status IN ('conflict', 'over_limit')) DESC, updated_at DESC, org_id
LIMIT sqlc.arg(row_limit);

-- name: AuthCustomerOrgCounts :many
SELECT status, count(*)::bigint AS orgs FROM auth_customer_orgs
WHERE app_id = sqlc.arg(app_id) AND account_id = sqlc.arg(account_id)
GROUP BY status;

-- name: AuthCustomerTenantGet :one
-- The tenant a linked organization follows.
SELECT id, account_id, external_ref, name, status, created_at, updated_at FROM platform_tenants
WHERE account_id = sqlc.arg(account_id) AND id = sqlc.arg(id);

-- name: AuthCustomerTenantByRef :one
-- A tenant that already uses the organization's ID as its external ref.
SELECT id, account_id, external_ref, name, status, created_at, updated_at FROM platform_tenants
WHERE account_id = sqlc.arg(account_id) AND external_ref = sqlc.arg(external_ref);

-- name: AuthCustomerTenantCount :one
SELECT count(*)::bigint FROM platform_tenants WHERE account_id = sqlc.arg(account_id);

-- name: AuthCustomerTenantCreate :one
INSERT INTO platform_tenants (account_id, external_ref, name)
VALUES (sqlc.arg(account_id), sqlc.arg(external_ref), sqlc.arg(name))
RETURNING id, account_id, external_ref, name, status, created_at, updated_at;

-- name: AuthCustomerTenantSuspend :one
-- Suspends the tenant; no row when it is already suspended.
UPDATE platform_tenants SET status = 'suspended', updated_at = now()
WHERE account_id = sqlc.arg(account_id) AND id = sqlc.arg(id) AND status <> 'suspended'
RETURNING id, account_id, external_ref, name, status, created_at, updated_at;
