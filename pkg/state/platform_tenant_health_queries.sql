-- name: GetPlatformTenantHealth :one
-- One tenant's current score (ADR-20261220191127 §2).
SELECT tenant_id, account_id, score, band, reasons, tenant_score, tenant_band, tenant_reasons,
       computed_at, band_event_day, drop_event_day
FROM platform_tenant_health
WHERE account_id = sqlc.arg(account_id) AND tenant_id = sqlc.arg(tenant_id);

-- name: UpsertPlatformTenantHealth :exec
-- Stores the current score; the event days are kept unless given.
INSERT INTO platform_tenant_health (tenant_id, account_id, score, band, reasons, tenant_score, tenant_band,
                                    tenant_reasons, computed_at, band_event_day, drop_event_day)
VALUES (sqlc.arg(tenant_id), sqlc.arg(account_id), sqlc.arg(score), sqlc.arg(band), sqlc.arg(reasons),
        sqlc.arg(tenant_score), sqlc.arg(tenant_band), sqlc.arg(tenant_reasons), sqlc.arg(computed_at),
        sqlc.narg(band_event_day), sqlc.narg(drop_event_day))
ON CONFLICT (tenant_id) DO UPDATE SET
    score = EXCLUDED.score, band = EXCLUDED.band, reasons = EXCLUDED.reasons,
    tenant_score = EXCLUDED.tenant_score, tenant_band = EXCLUDED.tenant_band,
    tenant_reasons = EXCLUDED.tenant_reasons, computed_at = EXCLUDED.computed_at,
    band_event_day = COALESCE(EXCLUDED.band_event_day, platform_tenant_health.band_event_day),
    drop_event_day = COALESCE(EXCLUDED.drop_event_day, platform_tenant_health.drop_event_day)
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
