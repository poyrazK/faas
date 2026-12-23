-- name: AddPlatformTenantRefusals :exec
-- Adds one gateway's batch to the daily counts (ADR-20261223120000 §2).
-- A tenant deleted since it was refused is skipped. Rows are locked in key
-- order, so two gateways' batches cannot deadlock.
INSERT INTO platform_tenant_refusal_days (tenant_id, day, kind, feature, account_id, refusals, last_refused_at)
SELECT r.tenant_id, r.day, r.kind, r.feature, t.account_id, r.refusals, r.last_refused_at
FROM (SELECT unnest(sqlc.arg(tenant_ids)::uuid[]) AS tenant_id, unnest(sqlc.arg(account_ids)::uuid[]) AS account_id,
             unnest(sqlc.arg(days)::date[]) AS day, unnest(sqlc.arg(kinds)::text[]) AS kind,
             unnest(sqlc.arg(features)::text[]) AS feature, unnest(sqlc.arg(refusals)::bigint[]) AS refusals,
             unnest(sqlc.arg(last_refused_ats)::timestamptz[]) AS last_refused_at) r
JOIN platform_tenants t ON t.id = r.tenant_id AND t.account_id = r.account_id
ORDER BY r.tenant_id, r.day, r.kind, r.feature
ON CONFLICT (tenant_id, day, kind, feature) DO UPDATE SET
    refusals = platform_tenant_refusal_days.refusals + EXCLUDED.refusals,
    last_refused_at = GREATEST(platform_tenant_refusal_days.last_refused_at, EXCLUDED.last_refused_at);

-- name: ListAccountPlatformTenantRefusals :many
-- An account's daily refusal counts from since, by tenant and day.
SELECT tenant_id::text AS tenant_id, day, kind, feature, refusals, last_refused_at
FROM platform_tenant_refusal_days
WHERE account_id = sqlc.arg(account_id) AND day >= sqlc.arg(since)
ORDER BY tenant_id, day, kind, feature;

-- name: CountPlatformTenantBudgetRefusalDays :many
-- Each tenant's UTC days since since on which its request budget refused a
-- request (ADR-20261223120000 §6).
SELECT tenant_id::text AS tenant_id, count(DISTINCT day)::bigint AS days
FROM platform_tenant_refusal_days
WHERE account_id = sqlc.arg(account_id) AND day >= sqlc.arg(since)
  AND kind IN ('requests_minute', 'requests_day')
GROUP BY tenant_id;

-- name: DeletePlatformTenantRefusalsBefore :execrows
-- Prunes counts older than the kept history.
DELETE FROM platform_tenant_refusal_days WHERE day < sqlc.arg(before);
