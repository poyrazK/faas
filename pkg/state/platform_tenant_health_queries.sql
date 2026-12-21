-- name: GetPlatformTenantHealth :one
-- One tenant's current score (ADR-20261220191127 §2).
SELECT tenant_id, account_id, score, band, reasons, tenant_score, tenant_band, tenant_reasons,
       computed_at, band_event_day, drop_event_day, published_band
FROM platform_tenant_health
WHERE account_id = sqlc.arg(account_id) AND tenant_id = sqlc.arg(tenant_id);

-- name: UpsertPlatformTenantHealth :exec
-- Stores the current score; the event days and published band are kept
-- unless given.
INSERT INTO platform_tenant_health (tenant_id, account_id, score, band, reasons, tenant_score, tenant_band,
                                    tenant_reasons, computed_at, band_event_day, drop_event_day, published_band)
VALUES (sqlc.arg(tenant_id), sqlc.arg(account_id), sqlc.arg(score), sqlc.arg(band), sqlc.arg(reasons),
        sqlc.arg(tenant_score), sqlc.arg(tenant_band), sqlc.arg(tenant_reasons), sqlc.arg(computed_at),
        sqlc.narg(band_event_day), sqlc.narg(drop_event_day), sqlc.narg(published_band))
ON CONFLICT (tenant_id) DO UPDATE SET
    score = EXCLUDED.score, band = EXCLUDED.band, reasons = EXCLUDED.reasons,
    tenant_score = EXCLUDED.tenant_score, tenant_band = EXCLUDED.tenant_band,
    tenant_reasons = EXCLUDED.tenant_reasons, computed_at = EXCLUDED.computed_at,
    band_event_day = COALESCE(EXCLUDED.band_event_day, platform_tenant_health.band_event_day),
    drop_event_day = COALESCE(EXCLUDED.drop_event_day, platform_tenant_health.drop_event_day),
    published_band = COALESCE(EXCLUDED.published_band, platform_tenant_health.published_band)
WHERE platform_tenant_health.account_id = EXCLUDED.account_id;

-- name: UpsertPlatformTenantHealthDay :exec
-- The tenant's point for one UTC day: the day's latest score.
INSERT INTO platform_tenant_health_days (tenant_id, day, account_id, score, band)
VALUES (sqlc.arg(tenant_id), sqlc.arg(day), sqlc.arg(account_id), sqlc.arg(score), sqlc.arg(band))
ON CONFLICT (tenant_id, day) DO UPDATE SET score = EXCLUDED.score, band = EXCLUDED.band
WHERE platform_tenant_health_days.account_id = EXCLUDED.account_id;

-- name: ListPlatformTenantHealthDays :many
-- A tenant's daily points from since, oldest first.
SELECT day, score, band
FROM platform_tenant_health_days
WHERE account_id = sqlc.arg(account_id) AND tenant_id = sqlc.arg(tenant_id) AND day >= sqlc.arg(since)
ORDER BY day;

-- name: DeletePlatformTenantHealthDaysBefore :execrows
-- Prunes points older than the kept history.
DELETE FROM platform_tenant_health_days WHERE day < sqlc.arg(before);

-- name: ListPlatformTenantHealthAccounts :many
-- Accounts with platform tenants after after, in ID order: the hourly pass
-- walks them (ADR-20261220191127 §2).
SELECT DISTINCT account_id::text AS account_id
FROM platform_tenants
WHERE account_id > sqlc.arg(after)::uuid
ORDER BY 1
LIMIT sqlc.arg(row_limit);

-- name: ListAccountPlatformTenantHealth :many
-- Every stored score of an account, without reasons.
SELECT tenant_id::text AS tenant_id, score, band, reasons, computed_at, band_event_day, drop_event_day, published_band
FROM platform_tenant_health
WHERE account_id = sqlc.arg(account_id);

-- name: ListAccountPlatformTenantHealthDays :many
-- Every daily point of an account from since, by tenant and day.
SELECT tenant_id::text AS tenant_id, day, score, band
FROM platform_tenant_health_days
WHERE account_id = sqlc.arg(account_id) AND day >= sqlc.arg(since)
ORDER BY tenant_id, day;

-- name: CountPlatformTenantOverdueStatements :many
-- Each tenant's exported statements still unpaid past their due date, as of
-- a fresh payment status (the overdue rule of ADR-1324 without its grace).
SELECT s.platform_tenant_id::text AS tenant_id, count(*)::bigint AS overdue
FROM usage_statement_invoice_exports e
JOIN platform_tenant_statements s ON s.id = e.statement_id AND s.account_id = e.account_id
WHERE e.account_id = sqlc.arg(account_id) AND e.source_kind = 'platform_tenant' AND e.status = 'completed'
  AND e.payment_status IN ('open', 'uncollectible') AND e.due_at IS NOT NULL
  AND COALESCE(e.amount_remaining_minor, 1) > 0
  AND e.due_at <= sqlc.arg(now)::timestamptz AND e.status_synced_at >= sqlc.arg(fresh_since)::timestamptz
GROUP BY s.platform_tenant_id;

-- name: CountPlatformTenantAILimitRefusals :many
-- Each tenant's UTC days since since on which an AI customer limit (its own,
-- its plan's or the integration's) refused a call.
SELECT e.platform_tenant_id::text AS tenant_id, count(*)::bigint AS refusals
FROM outbound_ai_customer_limit_events e
JOIN outbound_integrations i ON i.id = e.integration_id
WHERE i.account_id = sqlc.arg(account_id) AND e.event = 'reached' AND e.usage_date >= sqlc.arg(since)::date
GROUP BY e.platform_tenant_id;

-- name: ListPlatformTenantTrialsEnding :many
-- Trials ending in (now, until], and whether a plan was assigned since the
-- trial started.
SELECT t.platform_tenant_id::text AS tenant_id, t.ends_at,
       EXISTS (SELECT 1 FROM platform_tenant_plan_assignments a
               WHERE a.account_id = t.account_id AND a.tenant_id = t.platform_tenant_id
                 AND a.created_at >= t.starts_at)::boolean AS plan_after
FROM platform_tenant_trials t
WHERE t.account_id = sqlc.arg(account_id) AND t.ends_at > sqlc.arg(now)::timestamptz
  AND t.ends_at <= sqlc.arg(until)::timestamptz;

-- name: PublishCustomerHealthEvent :exec
-- Publishes one gregale.customers event (ADR-20261220191127 §3).
SELECT publish_platform_event(sqlc.arg(account_id)::uuid, 'gregale.customers', sqlc.arg(event_type)::text,
                              sqlc.arg(data)::jsonb, NULL, NULL);
