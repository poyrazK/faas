-- ADR-20270101182500: analytics event history imports.

-- name: PruneAnalyticsImports :exec
-- Forgets imports whose events are all past the plan's retention.
DELETE FROM analytics_imports
WHERE environment_id = sqlc.arg(environment_id)::uuid AND created_at < sqlc.arg(created_before)::timestamptz;

-- name: CreateAnalyticsImport :execrows
-- Starts an import unless its fingerprint is known or the environment holds
-- max_imports imports.
INSERT INTO analytics_imports (account_id, environment_id, fingerprint, settings, name, from_at, until_at, created_at)
SELECT sqlc.arg(account_id)::uuid, sqlc.arg(environment_id)::uuid, sqlc.arg(fingerprint)::text, sqlc.arg(settings)::text,
       sqlc.arg(name)::text, sqlc.arg(from_at)::timestamptz, sqlc.arg(until_at)::timestamptz, sqlc.arg(created_at)::timestamptz
WHERE (SELECT count(*) FROM analytics_imports i WHERE i.environment_id = sqlc.arg(environment_id)::uuid) < sqlc.arg(max_imports)::bigint
ON CONFLICT (environment_id, fingerprint) DO NOTHING;

-- name: AnalyticsImportByFingerprint :one
SELECT * FROM analytics_imports
WHERE environment_id = sqlc.arg(environment_id)::uuid AND fingerprint = sqlc.arg(fingerprint)::text;

-- name: ListAnalyticsImports :many
SELECT * FROM analytics_imports
WHERE environment_id = sqlc.arg(environment_id)::uuid
ORDER BY created_at DESC, id;

-- name: LockAnalyticsImport :one
SELECT * FROM analytics_imports
WHERE environment_id = sqlc.arg(environment_id)::uuid AND id = sqlc.arg(id)::uuid
FOR UPDATE;

-- name: AddAnalyticsImportUsage :one
-- Takes events from the account's monthly import allowance; no row means
-- they do not fit.
INSERT INTO analytics_import_usage AS u (account_id, month, accepted)
SELECT sqlc.arg(account_id)::uuid, sqlc.arg(month)::date, sqlc.arg(accepted)::bigint
WHERE sqlc.arg(accepted)::bigint <= sqlc.arg(quota)::bigint
ON CONFLICT (account_id, month) DO UPDATE SET accepted = u.accepted + EXCLUDED.accepted
WHERE u.accepted + EXCLUDED.accepted <= sqlc.arg(quota)::bigint
RETURNING u.accepted;

-- name: ReturnAnalyticsImportUsage :exec
-- Gives an import's events back to the months they were taken from.
UPDATE analytics_import_usage u SET accepted = GREATEST(u.accepted - m.accepted, 0)
FROM analytics_import_months m
WHERE m.import_id = sqlc.arg(import_id)::uuid AND u.account_id = sqlc.arg(account_id)::uuid AND u.month = m.month;

-- name: KeepFlagEventNames :exec
-- Registered by hand, a name stays when the import that added it is undone.
UPDATE flag_event_names SET imported = false
WHERE environment_id = sqlc.arg(environment_id)::uuid AND name = ANY(sqlc.arg(names)::text[]) AND imported;

-- name: FreeImportedEventNames :exec
-- Forgets names only imports added once nothing holds an event of theirs.
DELETE FROM flag_event_names n
WHERE n.environment_id = sqlc.arg(environment_id)::uuid AND n.imported
  AND NOT EXISTS (SELECT 1 FROM analytics_events e WHERE e.environment_id = n.environment_id AND e.name = n.name)
  AND NOT EXISTS (SELECT 1 FROM flag_conversion_daily c WHERE c.environment_id = n.environment_id AND c.event_name = n.name);

-- name: RegisteredEventNames :many
SELECT name FROM flag_event_names WHERE environment_id = sqlc.arg(environment_id)::uuid ORDER BY name;

-- name: RegisteredPropertyKeys :many
SELECT key FROM analytics_property_keys WHERE environment_id = sqlc.arg(environment_id)::uuid ORDER BY key;

-- name: AddAnalyticsImportMonth :exec
-- Notes what an import took from a month's allowance.
INSERT INTO analytics_import_months AS m (import_id, month, accepted)
VALUES (sqlc.arg(import_id)::uuid, sqlc.arg(month)::date, sqlc.arg(accepted)::bigint)
ON CONFLICT (import_id, month) DO UPDATE SET accepted = m.accepted + EXCLUDED.accepted;

-- name: AnalyticsImportUsage :one
SELECT COALESCE((SELECT accepted FROM analytics_import_usage
                 WHERE account_id = sqlc.arg(account_id)::uuid AND month = sqlc.arg(month)::date), 0)::bigint AS accepted;

-- name: AdvanceAnalyticsImport :one
UPDATE analytics_imports
SET next_seq = next_seq + 1, accepted = accepted + sqlc.arg(accepted)::bigint, dropped = dropped + sqlc.arg(dropped)::bigint,
    status = CASE WHEN sqlc.arg(last)::boolean THEN 'complete' ELSE status END,
    completed_at = CASE WHEN sqlc.arg(last)::boolean THEN sqlc.arg(now)::timestamptz ELSE completed_at END
WHERE id = sqlc.arg(id)::uuid
RETURNING *;

-- name: MarkAnalyticsImportDeleting :exec
UPDATE analytics_imports SET status = 'deleting' WHERE id = sqlc.arg(id)::uuid;

-- name: DeleteAnalyticsImportEvents :execrows
DELETE FROM analytics_events
WHERE id IN (SELECT e.id FROM analytics_events e WHERE e.import_id = sqlc.arg(import_id)::uuid LIMIT sqlc.arg(max_rows)::int);

-- name: DeleteAnalyticsImport :exec
DELETE FROM analytics_imports WHERE id = sqlc.arg(id)::uuid;
