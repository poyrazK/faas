-- ADR-20270101150000: what the managed_postgres, models and provider_models
-- budget meters count. Read only; budgets price the result.

-- name: FinancialDatabaseUsage :many
-- A subject's usage per database this month, under the same waivers as
-- ManagedPostgresUsageForSubject.
SELECT u.database_id, d.name,
 COALESCE(sum(u.quantity) FILTER (WHERE u.meter='compute_unit_seconds'),0)::bigint AS compute_unit_seconds,
 COALESCE(sum(u.quantity) FILTER (WHERE u.meter='storage_byte_seconds'),0)::bigint AS storage_byte_seconds,
 COALESCE(sum(u.quantity) FILTER (WHERE u.meter='history_byte_seconds'),0)::bigint AS history_byte_seconds,
 COALESCE(sum(u.quantity) FILTER (WHERE u.meter='snapshot_byte_seconds'),0)::bigint AS snapshot_byte_seconds,
 COALESCE(sum(u.quantity) FILTER (WHERE u.meter='egress_bytes'),0)::bigint AS egress_bytes
FROM managed_postgres_usage u JOIN managed_postgres_databases d ON d.id=u.database_id
WHERE managed_postgres_usage_subject(d.org_id,d.account_id)=sqlc.arg(subject_id)::uuid
AND u.window_from>=sqlc.arg(period_start)::timestamptz AND u.window_from<sqlc.arg(period_end)::timestamptz
AND NOT EXISTS(SELECT 1 FROM managed_postgres_usage_waivers w WHERE w.database_id=u.database_id
 AND u.window_from>=w.waived_from AND (w.waived_until IS NULL OR u.window_to<=w.waived_until)
 AND NOT EXISTS(SELECT 1 FROM managed_postgres_usage_waivers p WHERE p.database_id=w.database_id
  AND p.waived_from<w.waived_from AND p.waived_from>w.waived_from-interval '30 days'))
GROUP BY u.database_id, d.name
ORDER BY u.database_id LIMIT sqlc.arg(row_limit)::integer;

-- name: FinancialDatabaseUsers :many
-- The apps each of the subject's databases was bound to at any time since the
-- period started. Unbinding an app does not hide what it used.
SELECT DISTINCT b.database_id, b.app_id, a.project_id, e.id AS environment_id
FROM managed_postgres_bindings b
JOIN managed_postgres_databases d ON d.id=b.database_id
JOIN apps a ON a.id=b.app_id
LEFT JOIN project_environments e ON e.project_id=a.project_id AND e.slug=b.scope
WHERE managed_postgres_usage_subject(d.org_id,d.account_id)=sqlc.arg(subject_id)::uuid
AND b.created_at<sqlc.arg(period_end)::timestamptz
AND (b.deleted_at IS NULL OR b.deleted_at>=sqlc.arg(period_start)::timestamptz)
ORDER BY b.database_id, b.app_id, e.id LIMIT sqlc.arg(row_limit)::integer;

-- name: FinancialDatabaseUsageThrough :one
-- How far the provider's reports reach for every ready database, or infinity
-- when there is none to wait for.
SELECT COALESCE(min(GREATEST(d.created_at, c.collected_until)),'infinity'::timestamptz)::timestamptz AS usage_through
FROM managed_postgres_databases d
LEFT JOIN LATERAL (SELECT max(v.collected_until) AS collected_until FROM managed_postgres_usage_coverage v
 WHERE v.database_id=d.id) c ON true
WHERE managed_postgres_usage_subject(d.org_id,d.account_id)=sqlc.arg(subject_id)::uuid
AND d.state='ready' AND d.accounting_required
-- A restore copy whose usage is reported under its source has none to wait for.
AND NOT EXISTS(SELECT 1 FROM managed_postgres_usage_coverage s WHERE s.database_id=d.id AND s.source_database_id IS NOT NULL);

-- name: FinancialModelSpend :many
-- AI gateway spend per calling app. A call counts for whoever pays for that
-- app, and a call with no app for the integration's owner.
WITH candidates AS (
 SELECT i.id, i.account_id, i.credential_source FROM outbound_integrations i WHERE i.account_id=sqlc.arg(subject_id)::uuid
 UNION
 SELECT i.id, i.account_id, i.credential_source FROM apps o
 JOIN outbound_app_bindings b ON b.app_id=o.id JOIN outbound_integrations i ON i.id=b.integration_id
 WHERE o.org_id=sqlc.arg(subject_id)::uuid
)
SELECT (c.credential_source='gregale')::boolean AS supplied, a.id AS app_id, a.project_id,
 sum(u.cost_millicents)::bigint AS cost_millicents
FROM candidates c JOIN outbound_ai_usage_daily u ON u.integration_id=c.id
LEFT JOIN apps a ON a.id::text=u.caller
WHERE u.usage_date>=sqlc.arg(first_day)::date AND u.usage_date<sqlc.arg(last_day)::date
AND COALESCE(managed_postgres_usage_subject(a.org_id,a.account_id),a.account_id,c.account_id)=sqlc.arg(subject_id)::uuid
GROUP BY 1, a.id, a.project_id
ORDER BY 1, a.id LIMIT sqlc.arg(row_limit)::integer;
