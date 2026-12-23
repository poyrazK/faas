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

-- name: ListPlatformTenantUpgradeRefusals :many
-- Refusals from since that still say a tenant wants more than it has
-- (ADR-20261223120000 §3): those after its current plan started, except of a
-- feature it has now. AI limits come from outboundd's once-a-day marks. A
-- suspended tenant has none. tenant_id limits the read to one tenant.
WITH current AS (
    SELECT DISTINCT ON (a.tenant_id) a.tenant_id, a.effective_from, p.features
    FROM platform_tenant_plan_assignments a
    JOIN platform_tenant_plans p ON p.id = a.plan_id
    WHERE a.account_id = sqlc.arg(account_id)::uuid AND a.effective_from <= sqlc.arg(now)::timestamptz
    ORDER BY a.tenant_id, a.effective_from DESC, a.created_at DESC
), refused AS (
    SELECT d.tenant_id, d.day, d.kind, d.feature, d.refusals, d.last_refused_at
    FROM platform_tenant_refusal_days d
    WHERE d.account_id = sqlc.arg(account_id)::uuid AND d.day >= sqlc.arg(since)::date
    UNION ALL
    SELECT e.platform_tenant_id, e.usage_date, 'ai_' || e.limit_kind, '', count(*)::bigint, max(e.created_at)
    FROM outbound_ai_customer_limit_events e
    JOIN outbound_integrations i ON i.id = e.integration_id
    WHERE i.account_id = sqlc.arg(account_id)::uuid AND e.event = 'reached' AND e.usage_date >= sqlc.arg(since)::date
    GROUP BY e.platform_tenant_id, e.usage_date, e.limit_kind
)
SELECT r.tenant_id::text AS tenant_id, r.day::date AS day, r.kind::text AS kind, r.feature::text AS feature,
       r.refusals::bigint AS refusals, r.last_refused_at::timestamptz AS last_refused_at
FROM refused r
JOIN platform_tenants t ON t.id = r.tenant_id AND t.account_id = sqlc.arg(account_id)::uuid AND t.status <> 'suspended'
LEFT JOIN current c ON c.tenant_id = r.tenant_id
WHERE (sqlc.narg(tenant_id)::uuid IS NULL OR r.tenant_id = sqlc.narg(tenant_id)::uuid)
  AND (c.effective_from IS NULL OR r.last_refused_at > c.effective_from)
  AND (r.kind <> 'feature' OR (
       c.features IS NOT NULL AND NOT (r.feature = ANY (c.features))
       AND NOT EXISTS (SELECT 1 FROM platform_tenant_feature_grants g
                       WHERE g.tenant_id = r.tenant_id AND g.feature_key = r.feature
                         AND (g.expires_at IS NULL OR g.expires_at > sqlc.arg(now)::timestamptz))))
ORDER BY r.tenant_id, r.day, r.kind, r.feature;

-- name: ListPlatformTenantUpgradeSignals :many
-- When each of the account's tenants last had customer.upgrade_signal.
SELECT tenant_id::text AS tenant_id, published_at
FROM platform_tenant_upgrade_signals
WHERE account_id = sqlc.arg(account_id);

-- name: UpsertPlatformTenantUpgradeSignal :execrows
-- Marks the tenant's signal published; no row when the tenant is gone.
INSERT INTO platform_tenant_upgrade_signals (tenant_id, account_id, published_at)
SELECT t.id, t.account_id, sqlc.arg(published_at)::timestamptz
FROM platform_tenants t
WHERE t.id = sqlc.arg(tenant_id) AND t.account_id = sqlc.arg(account_id)
ON CONFLICT (tenant_id) DO UPDATE SET published_at = EXCLUDED.published_at;
