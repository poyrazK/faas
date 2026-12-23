-- name: ProductCustomerKeyCountLive :one
SELECT count(*)::bigint FROM product_control_customer_keys
WHERE account_id=$1 AND app_id=$2 AND tenant_id=$3 AND revoked_at IS NULL AND expires_at > sqlc.arg(observed_at);

-- name: ProductCustomerKeyInsert :exec
INSERT INTO product_control_customer_keys
(id,account_id,app_id,tenant_id,auth_app_id,auth_organization_id,prefix,secret_hash,name,permissions,features,
 monthly_starts,monthly_units,creator_actor_id,creator_role,replaces_key_id,created_at,expires_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18);

-- name: ProductCustomerKeyList :many
SELECT * FROM product_control_customer_keys
WHERE account_id=$1 AND app_id=$2 AND tenant_id=$3
ORDER BY created_at DESC, id DESC LIMIT sqlc.arg(page_limit);

-- name: ProductCustomerKeyGet :one
SELECT * FROM product_control_customer_keys
WHERE account_id=$1 AND app_id=$2 AND tenant_id=$3 AND id=$4;

-- name: ProductCustomerKeyByPrefix :one
SELECT * FROM product_control_customer_keys WHERE prefix=$1;

-- name: ProductCustomerKeyRevoke :execrows
UPDATE product_control_customer_keys SET revoked_at=sqlc.arg(revoked_at), revoked_by=sqlc.arg(revoked_by)
WHERE account_id=$1 AND app_id=$2 AND tenant_id=$3 AND id=$4 AND revoked_at IS NULL;

-- name: ProductCustomerKeyTouch :exec
UPDATE product_control_customer_keys SET last_used_at=sqlc.arg(used_at)
WHERE id=$1 AND (last_used_at IS NULL OR last_used_at < sqlc.arg(touch_before));

-- A key's month at admission, counted like the plan's caps: every start, and
-- units as ProductControlUnitsInUse holds them (ADR-20261216185411).
-- name: ProductCustomerKeyUsage :one
SELECT count(*)::bigint AS starts,
 coalesce(sum(CASE WHEN w.operation_id IS NOT NULL THEN 0 WHEN r.resolved_state='' THEN r.max_units WHEN r.resolved_state='succeeded' THEN r.units ELSE 0 END),0)::bigint AS units_in_use
FROM product_control_receipts r LEFT JOIN product_control_waivers w USING(operation_id)
WHERE r.customer_key_id=sqlc.arg(customer_key_id) AND r.period=sqlc.arg(period);

-- What each listed key of a customer started in a month, with the charge and
-- units the month's billing review counts (ProductBillingLines). It reads
-- only those keys' receipts (product_control_receipts_customer_key), never
-- the customer's whole month.
-- name: ProductCustomerKeyUsageTotals :many
SELECT r.customer_key_id, count(*)::bigint AS starts,
 count(*) FILTER (WHERE r.resolved_state='succeeded' AND w.operation_id IS NULL)::bigint AS succeeded,
 coalesce(sum(CASE WHEN r.resolved_state='succeeded' AND w.operation_id IS NULL THEN r.units ELSE 0 END),0)::bigint AS units,
 coalesce(sum(CASE WHEN r.resolved_state='succeeded' AND w.operation_id IS NULL THEN r.unit_price_millicents+r.usage_amount_millicents ELSE 0 END),0)::bigint AS amount_millicents
FROM product_control_receipts r LEFT JOIN product_control_waivers w USING(operation_id)
WHERE r.customer_key_id = ANY(sqlc.arg(key_ids)::uuid[]) AND r.period=sqlc.arg(period)
 AND r.account_id=sqlc.arg(account_id) AND r.app_id=sqlc.arg(app_id) AND r.tenant_id=sqlc.arg(tenant_id)
GROUP BY r.customer_key_id;
