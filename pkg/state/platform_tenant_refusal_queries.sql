-- name: AddPlatformTenantRefusals :exec
-- Adds one gateway's batch to the daily counts (ADR-20261223120000 §2), each
-- row under the limit that refused and the plan the tenant had then. features holds
-- comma-joined keys. A tenant deleted since it was refused is skipped. Rows
-- are locked in key order, so two gateways' batches cannot deadlock.
INSERT INTO platform_tenant_refusal_days (tenant_id, day, kind, features, plan_from, limit_value, account_id, refusals, last_refused_at)
SELECT r.tenant_id, r.day, r.kind, string_to_array(r.features, ','), COALESCE(plan.effective_from, 'epoch'), r.limit_value, t.account_id,
       sum(r.refusals)::bigint, max(r.last_refused_at)
FROM (SELECT unnest(sqlc.arg(tenant_ids)::uuid[]) AS tenant_id, unnest(sqlc.arg(account_ids)::uuid[]) AS account_id,
             unnest(sqlc.arg(days)::date[]) AS day, unnest(sqlc.arg(kinds)::text[]) AS kind,
             unnest(sqlc.arg(features)::text[]) AS features, unnest(sqlc.arg(refusals)::bigint[]) AS refusals,
             unnest(sqlc.arg(limit_values)::bigint[]) AS limit_value,
             unnest(sqlc.arg(last_refused_ats)::timestamptz[]) AS last_refused_at) r
JOIN platform_tenants t ON t.id = r.tenant_id AND t.account_id = r.account_id
LEFT JOIN LATERAL (
    SELECT a.effective_from FROM platform_tenant_plan_assignments a
    WHERE a.tenant_id = r.tenant_id AND a.effective_from <= r.last_refused_at
    ORDER BY a.effective_from DESC LIMIT 1) plan ON true
GROUP BY 1, 2, 3, 4, 5, 6, 7
ORDER BY 1, 2, 3, 4, 5, 6
ON CONFLICT (tenant_id, day, kind, features, plan_from, limit_value) DO UPDATE SET
    refusals = platform_tenant_refusal_days.refusals + EXCLUDED.refusals,
    last_refused_at = GREATEST(platform_tenant_refusal_days.last_refused_at, EXCLUDED.last_refused_at);

-- name: ListAccountPlatformTenantRefusals :many
-- An account's daily refusal counts from since, by tenant, day, plan and
-- limit.
SELECT tenant_id::text AS tenant_id, day, kind, features, limit_value, refusals, last_refused_at
FROM platform_tenant_refusal_days
WHERE account_id = sqlc.arg(account_id) AND day >= sqlc.arg(since)
ORDER BY tenant_id, day, kind, features, plan_from, limit_value;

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
-- (ADR-20261223120000 §3): those under its current plan, by a limit that has
-- not been raised or removed since, with only the features it still lacks and
-- a route still needs. AI limits come from outboundd's once-a-day marks and
-- are resolved as it does: the customer's own, else its plan's, else the
-- integration's. own_limit is whether one is the customer's own, limit_value
-- the highest limit now in force, default_limit the lowest an integration
-- gives a customer whose plan sets none (0 is no limit). A tenant that is
-- suspended or about to change plan has none. tenant_id limits the read to
-- one tenant.
WITH current AS (
    SELECT DISTINCT ON (a.tenant_id) a.tenant_id, a.effective_from, p.features,
           p.ai_customer_daily_token_limit AS ai_tokens, p.ai_customer_daily_cost_limit_millicents AS ai_cost
    FROM platform_tenant_plan_assignments a
    JOIN platform_tenant_plans p ON p.id = a.plan_id
    WHERE a.account_id = sqlc.arg(account_id)::uuid AND a.effective_from <= sqlc.arg(now)::timestamptz
    ORDER BY a.tenant_id, a.effective_from DESC, a.created_at DESC
), refused AS (
    SELECT d.tenant_id, d.day, d.kind, d.features, d.refusals, d.last_refused_at,
           d.limit_value AS refused_at_limit, false AS own_limit, NULL::bigint AS default_limit,
           CASE d.kind WHEN 'requests_minute' THEN NULLIF(b.max_requests_per_minute, 0)
                       WHEN 'requests_day' THEN NULLIF(b.max_requests_per_day, 0)
                       WHEN 'spend_cap' THEN s.monthly_cap_millicents END AS limit_now
    FROM platform_tenant_refusal_days d
    LEFT JOIN platform_tenant_request_budgets b ON b.tenant_id = d.tenant_id
    LEFT JOIN platform_tenant_spend_caps s ON s.platform_tenant_id = d.tenant_id
    WHERE d.account_id = sqlc.arg(account_id)::uuid AND d.day >= sqlc.arg(since)::date
    UNION ALL
    SELECT e.platform_tenant_id, e.usage_date, 'ai_' || e.limit_kind, '{}'::text[], 1::bigint,
           COALESCE(e.last_refused_at, e.created_at), e.limit_value, ai.own IS NOT NULL, ai.fallback,
           COALESCE(ai.own, ai.plan, ai.fallback)
    FROM outbound_ai_customer_limit_events e
    JOIN outbound_integrations i ON i.id = e.integration_id
    LEFT JOIN outbound_ai_customer_limits o ON o.integration_id = e.integration_id AND o.platform_tenant_id = e.platform_tenant_id
    LEFT JOIN current c ON c.tenant_id = e.platform_tenant_id
    CROSS JOIN LATERAL (
        SELECT CASE e.limit_kind WHEN 'tokens' THEN o.daily_token_limit ELSE o.daily_cost_limit_millicents END AS own,
               CASE e.limit_kind WHEN 'tokens' THEN c.ai_tokens ELSE c.ai_cost END AS plan,
               CASE e.limit_kind WHEN 'tokens' THEN i.ai_customer_daily_token_limit
                                 ELSE i.ai_customer_daily_cost_limit_millicents END AS fallback) ai
    WHERE i.account_id = sqlc.arg(account_id)::uuid AND e.event = 'reached' AND e.usage_date >= sqlc.arg(since)::date
), lacking AS (
    SELECT r.tenant_id, r.day, r.kind, r.refusals, r.last_refused_at, r.own_limit, r.limit_now, r.default_limit,
           ARRAY(SELECT f FROM unnest(r.features) f
                 WHERE c.features IS NOT NULL AND NOT (f = ANY (c.features))
                   AND NOT EXISTS (SELECT 1 FROM platform_tenant_feature_grants g
                                   WHERE g.tenant_id = r.tenant_id AND g.feature_key = f
                                     AND (g.expires_at IS NULL OR g.expires_at > sqlc.arg(now)::timestamptz))
                   AND EXISTS (SELECT 1 FROM platform_tenant_feature_routes fr
                               JOIN apps ON apps.id = fr.app_id AND apps.status <> 'deleted'
                               WHERE fr.account_id = sqlc.arg(account_id)::uuid AND fr.feature_key = f)
                 ORDER BY f)::text[] AS features
    FROM refused r
    JOIN platform_tenants t ON t.id = r.tenant_id AND t.account_id = sqlc.arg(account_id)::uuid AND t.status <> 'suspended'
    LEFT JOIN current c ON c.tenant_id = r.tenant_id
    WHERE (sqlc.narg(tenant_id)::uuid IS NULL OR r.tenant_id = sqlc.narg(tenant_id)::uuid)
      AND (c.effective_from IS NULL OR r.last_refused_at >= c.effective_from)
      AND (r.kind = 'feature' OR r.limit_now <= COALESCE(r.refused_at_limit, r.limit_now))
      AND NOT EXISTS (SELECT 1 FROM platform_tenant_plan_assignments next
                      WHERE next.tenant_id = r.tenant_id AND next.effective_from > sqlc.arg(now)::timestamptz)
      AND NOT EXISTS (SELECT 1 FROM platform_tenant_plan_changes change
                      WHERE change.tenant_id = r.tenant_id AND change.status = 'pending')
)
SELECT l.tenant_id::text AS tenant_id, l.day::date AS day, l.kind::text AS kind, l.features,
       sum(l.refusals)::bigint AS refusals, max(l.last_refused_at)::timestamptz AS last_refused_at,
       bool_or(l.own_limit)::boolean AS own_limit, COALESCE(max(l.limit_now), 0)::bigint AS limit_value,
       COALESCE(min(l.default_limit), 0)::bigint AS default_limit
FROM lacking l
WHERE l.kind <> 'feature' OR cardinality(l.features) > 0
GROUP BY l.tenant_id, l.day, l.kind, l.features
ORDER BY l.tenant_id, l.day, l.kind, l.features;

-- name: ListPlatformTenantUpgradeSignals :many
-- When each of the account's tenants last had customer.upgrade_signal, and
-- the last refusal it counted.
SELECT tenant_id::text AS tenant_id, published_at, refused_through
FROM platform_tenant_upgrade_signals
WHERE account_id = sqlc.arg(account_id);

-- name: UpsertPlatformTenantUpgradeSignal :execrows
-- Marks the tenant's signal published; no row when the tenant is gone.
INSERT INTO platform_tenant_upgrade_signals (tenant_id, account_id, published_at, refused_through)
SELECT t.id, t.account_id, sqlc.arg(published_at)::timestamptz, sqlc.arg(refused_through)::timestamptz
FROM platform_tenants t
WHERE t.id = sqlc.arg(tenant_id) AND t.account_id = sqlc.arg(account_id)
ON CONFLICT (tenant_id) DO UPDATE SET published_at = EXCLUDED.published_at, refused_through = EXCLUDED.refused_through;
