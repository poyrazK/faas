-- name: CustomerMarginRuleAccounts :many
-- Accounts with an enabled negative_margin_customers rule
-- (ADR-20261209093623 amendment 1), after the given account, in order.
SELECT DISTINCT account_id FROM alert_rules
WHERE metric = 'negative_margin_customers' AND enabled AND account_id > sqlc.arg(after)::uuid
ORDER BY account_id
LIMIT sqlc.arg(row_limit);

-- name: UpsertCustomerMarginCheck :exec
INSERT INTO customer_margin_checks (account_id, period_start, checked_at, negative_customers)
VALUES (sqlc.arg(account_id), sqlc.arg(period_start), sqlc.arg(checked_at), sqlc.arg(negative_customers))
ON CONFLICT (account_id) DO UPDATE
SET period_start = excluded.period_start, checked_at = excluded.checked_at,
    negative_customers = excluded.negative_customers;

-- name: DeleteCustomerMarginNegatives :exec
DELETE FROM customer_margin_negatives WHERE account_id = sqlc.arg(account_id);

-- name: InsertCustomerMarginNegative :exec
INSERT INTO customer_margin_negatives (account_id, platform_tenant_id, margin_millicents, cost_millicents, revenue_millicents)
VALUES (sqlc.arg(account_id), sqlc.arg(platform_tenant_id), sqlc.arg(margin_millicents), sqlc.arg(cost_millicents), sqlc.arg(revenue_millicents));

-- name: GetCustomerMarginCheck :one
SELECT account_id, period_start, checked_at, negative_customers
FROM customer_margin_checks WHERE account_id = sqlc.arg(account_id);

-- name: ListCustomerMarginNegatives :many
-- The most negative first, with each customer's name and reference.
SELECT n.platform_tenant_id, t.name, t.external_ref, n.margin_millicents, n.cost_millicents, n.revenue_millicents
FROM customer_margin_negatives n
JOIN platform_tenants t ON t.account_id = n.account_id AND t.id = n.platform_tenant_id
WHERE n.account_id = sqlc.arg(account_id)
ORDER BY n.margin_millicents, n.platform_tenant_id
LIMIT sqlc.arg(row_limit);
