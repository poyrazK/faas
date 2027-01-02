-- ADR 20261205221000: analytics event sources and export.

-- name: CreateAnalyticsIngestKey :one
-- Inserts the key unless the environment already holds max_keys active keys;
-- no row means the limit was reached.
INSERT INTO analytics_ingest_keys (account_id, project_id, environment_id, kind, name, key_hash, key_prefix, allowed_origins, created_by)
SELECT sqlc.arg(account_id)::uuid, sqlc.arg(project_id)::uuid, sqlc.arg(environment_id)::uuid, sqlc.arg(kind)::text,
       sqlc.arg(name)::text, sqlc.arg(key_hash)::bytea, sqlc.arg(key_prefix)::text, sqlc.arg(allowed_origins)::text[],
       sqlc.arg(created_by)::text
WHERE (SELECT count(*) FROM analytics_ingest_keys k
       WHERE k.environment_id = sqlc.arg(environment_id)::uuid AND k.revoked_at IS NULL) < sqlc.arg(max_keys)::bigint
RETURNING id, account_id, project_id, environment_id, kind, name, key_prefix, allowed_origins, created_by, created_at, last_used_at, revoked_at;

-- name: ListAnalyticsIngestKeys :many
SELECT id, account_id, project_id, environment_id, kind, name, key_prefix, allowed_origins, created_by, created_at, last_used_at, revoked_at
FROM analytics_ingest_keys
WHERE environment_id = sqlc.arg(environment_id)::uuid AND revoked_at IS NULL
ORDER BY created_at, id;

-- name: RevokeAnalyticsIngestKey :execrows
UPDATE analytics_ingest_keys SET revoked_at = sqlc.arg(revoked_at)::timestamptz
WHERE environment_id = sqlc.arg(environment_id)::uuid AND id = sqlc.arg(id)::uuid AND revoked_at IS NULL;

-- name: AnalyticsIngestKeyByHash :one
SELECT id, account_id, project_id, environment_id, kind, name, key_prefix, allowed_origins, created_by, created_at, last_used_at, revoked_at
FROM analytics_ingest_keys
WHERE key_hash = sqlc.arg(key_hash)::bytea AND revoked_at IS NULL;

-- name: TouchAnalyticsIngestKey :exec
-- At most one write a minute per key.
UPDATE analytics_ingest_keys SET last_used_at = sqlc.arg(at)::timestamptz
WHERE id = sqlc.arg(id)::uuid AND (last_used_at IS NULL OR last_used_at < sqlc.arg(at)::timestamptz - interval '1 minute');

-- name: PlatformTenantIDsByExternalRef :many
SELECT id, external_ref FROM platform_tenants
WHERE account_id = sqlc.arg(account_id)::uuid AND external_ref = ANY(sqlc.arg(refs)::text[]) AND status = 'active';

-- name: InsertAnalyticsEventsFrom :exec
-- InsertAnalyticsEvents with the events' source. The arrays are parallel; an
-- empty subject hash is no subject, and a NULL customer an anonymous
-- visitor (ADR-20261220100138 §3).
INSERT INTO analytics_events (account_id, environment_id, customer_id, subject_hash, name, at, value, properties, flags, source, import_id)
SELECT sqlc.arg(account_id)::uuid, sqlc.arg(environment_id)::uuid, u.customer_id, NULLIF(u.subject_hash, ''::bytea),
       u.name, u.at, u.value, u.properties::jsonb, u.flags::jsonb, sqlc.arg(source)::text, sqlc.narg(import_id)::uuid
FROM (
    SELECT unnest(sqlc.arg(customer_ids)::uuid[]) AS customer_id, unnest(sqlc.arg(subject_hashes)::bytea[]) AS subject_hash,
           unnest(sqlc.arg(names)::text[]) AS name, unnest(sqlc.arg(ats)::timestamptz[]) AS at,
           unnest(sqlc.arg(event_values)::bigint[]) AS value, unnest(sqlc.arg(properties)::text[]) AS properties,
           unnest(sqlc.arg(flags)::text[]) AS flags
) u;

-- name: AnalyticsEnvironmentSettings :one
SELECT environment_id, account_id, request_events, request_cursor_at, request_cursor_id, updated_at
FROM analytics_environment_settings WHERE environment_id = sqlc.arg(environment_id)::uuid;

-- name: SetAnalyticsRequestEvents :one
-- Turning request events on starts the fold cursor now: no backfill.
INSERT INTO analytics_environment_settings (environment_id, account_id, request_events, request_cursor_at, updated_at)
VALUES (sqlc.arg(environment_id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(request_events)::boolean,
        sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz)
ON CONFLICT (environment_id) DO UPDATE SET
    request_events = EXCLUDED.request_events,
    request_cursor_at = CASE WHEN EXCLUDED.request_events AND NOT analytics_environment_settings.request_events
                             THEN EXCLUDED.request_cursor_at ELSE analytics_environment_settings.request_cursor_at END,
    request_cursor_id = CASE WHEN EXCLUDED.request_events AND NOT analytics_environment_settings.request_events
                             THEN NULL ELSE analytics_environment_settings.request_cursor_id END,
    updated_at = EXCLUDED.updated_at
RETURNING environment_id, account_id, request_events, request_cursor_at, request_cursor_id, updated_at;

-- name: AnalyticsRequestEventEnvironments :many
SELECT s.environment_id, s.account_id, e.project_id, e.slug AS environment_slug, s.request_cursor_at, s.request_cursor_id
FROM analytics_environment_settings s
JOIN project_environments e ON e.id = s.environment_id
WHERE s.request_events
ORDER BY s.environment_id;

-- name: RequestTelemetryForAnalytics :many
-- Request telemetry rows of the environment's non-preview apps with a
-- verified customer, after the cursor, oldest first.
SELECT t.id, t.received_at, t.platform_tenant_id, t.route, t.method, t.status, t.latency_ms, t.count, t.flag_evidence
FROM request_telemetry t
JOIN deployments d ON d.id = t.deployment_id
JOIN apps a ON a.id = t.app_id
WHERE t.account_id = sqlc.arg(account_id)::uuid
  AND a.project_id = sqlc.arg(project_id)::uuid
  AND COALESCE(a.preview_of_slug, '') = ''
  AND (d.scope = sqlc.arg(environment_slug)::text OR (d.scope = 'default' AND sqlc.arg(environment_slug)::text = 'production'))
  AND t.platform_tenant_id IS NOT NULL
  AND (t.received_at, t.id) > (sqlc.arg(cursor_at)::timestamptz, sqlc.arg(cursor_id)::uuid)
  AND t.received_at < sqlc.arg(until)::timestamptz
ORDER BY t.received_at, t.id
LIMIT sqlc.arg(row_limit)::int;

-- name: AdvanceAnalyticsRequestCursor :exec
UPDATE analytics_environment_settings
SET request_cursor_at = sqlc.arg(cursor_at)::timestamptz, request_cursor_id = sqlc.arg(cursor_id)::uuid
WHERE environment_id = sqlc.arg(environment_id)::uuid AND request_events;

-- name: ExportAnalyticsEvents :many
-- One page of an environment's events, oldest first, after the cursor id.
SELECT id, name, at, customer_id, subject_hash, value, properties, flags, source
FROM analytics_events
WHERE environment_id = sqlc.arg(environment_id)::uuid
  AND at >= sqlc.arg(from_at)::timestamptz AND at < sqlc.arg(until_at)::timestamptz
  AND (sqlc.arg(name)::text = '' OR name = sqlc.arg(name)::text)
  AND id > sqlc.arg(after_id)::bigint
ORDER BY id
LIMIT sqlc.arg(row_limit)::int;

-- name: CreateAnalyticsExportDestination :one
INSERT INTO analytics_export_destinations (account_id, project_id, environment_id, kind, name, config, secret_sealed, cursor_event_id, exported_through_day)
SELECT sqlc.arg(account_id)::uuid, sqlc.arg(project_id)::uuid, sqlc.arg(environment_id)::uuid, sqlc.arg(kind)::text,
       sqlc.arg(name)::text, sqlc.arg(config)::jsonb, sqlc.arg(secret_sealed)::bytea,
       COALESCE((SELECT max(e.id) FROM analytics_events e WHERE e.environment_id = sqlc.arg(environment_id)::uuid), 0),
       sqlc.narg(exported_through_day)::date
WHERE (SELECT count(*) FROM analytics_export_destinations d
       WHERE d.environment_id = sqlc.arg(environment_id)::uuid) < sqlc.arg(max_destinations)::bigint
RETURNING id, account_id, project_id, environment_id, kind, name, config, secret_sealed, enabled, exported_through_day,
          cursor_event_id, next_attempt_at, last_success_at, last_error, created_at;

-- name: ListAnalyticsExportDestinations :many
SELECT id, account_id, project_id, environment_id, kind, name, config, secret_sealed, enabled, exported_through_day,
       cursor_event_id, next_attempt_at, last_success_at, last_error, created_at
FROM analytics_export_destinations
WHERE environment_id = sqlc.arg(environment_id)::uuid
ORDER BY name;

-- name: DeleteAnalyticsExportDestination :execrows
DELETE FROM analytics_export_destinations
WHERE environment_id = sqlc.arg(environment_id)::uuid AND name = sqlc.arg(name)::text;

-- name: ClaimAnalyticsExportDestinations :many
-- Leases due destinations to one meterd for lease_seconds.
UPDATE analytics_export_destinations d
SET lease_until = sqlc.arg(now)::timestamptz + make_interval(secs => sqlc.arg(lease_seconds)::float8)
WHERE d.id IN (
    SELECT c.id FROM analytics_export_destinations c
    WHERE c.enabled AND c.next_attempt_at <= sqlc.arg(now)::timestamptz
      AND (c.lease_until IS NULL OR c.lease_until < sqlc.arg(now)::timestamptz)
    ORDER BY c.next_attempt_at
    LIMIT sqlc.arg(row_limit)::int
    FOR UPDATE SKIP LOCKED)
RETURNING d.id, d.account_id, d.project_id, d.environment_id, d.kind, d.name, d.config, d.secret_sealed, d.enabled,
          d.exported_through_day, d.cursor_event_id, d.next_attempt_at, d.last_success_at, d.last_error, d.created_at;

-- name: SettleAnalyticsExportDestination :exec
-- Records a run's outcome and releases the lease. A failed run keeps the
-- cursor where the last success left it.
UPDATE analytics_export_destinations
SET lease_until = NULL,
    next_attempt_at = sqlc.arg(next_attempt_at)::timestamptz,
    cursor_event_id = GREATEST(cursor_event_id, sqlc.arg(cursor_event_id)::bigint),
    exported_through_day = COALESCE(GREATEST(exported_through_day, sqlc.narg(exported_through_day)::date), sqlc.narg(exported_through_day)::date, exported_through_day),
    last_success_at = CASE WHEN sqlc.arg(succeeded)::boolean THEN sqlc.arg(now)::timestamptz ELSE last_success_at END,
    last_error = sqlc.arg(last_error)::text
WHERE id = sqlc.arg(id)::uuid;
